package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"

	"webbench/pkg/wbui"
)

const dockerReceiver = "wb-docker-content"

func newWBDockerApp() *wbui.App {
	return &wbui.App{ID: "wbdocker", Name: "WBDocker", Icon: "tool", Width: 1100, Height: 580,
		Comment: "Docker containers and images",
		Render: func(r *http.Request) wbui.Node {
			return wbui.Receiver(dockerReceiver, renderDocker(r.Context(), "", ""))
		}}
}

type dockerContext struct {
	Name, DockerEndpoint string
	Current              bool
}
type dockerContainer struct{ ID, Names, Image, State, Status, Size string }
type dockerStats struct{ ID, CPUPerc, MemUsage, MemPerc string }
type dockerImage struct{ ID, Repository, Tag, Size string }

// Docker is invoked directly with a fixed command vocabulary, never through a shell.
func runDocker(ctx context.Context, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "docker", args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	output, err := cmd.Output()
	if ctx.Err() != nil {
		return nil, fmt.Errorf("Docker command timed out or was cancelled: %w", ctx.Err())
	}
	if err != nil {
		message := strings.TrimSpace(stderr.String())
		if message == "" {
			message = err.Error()
		}
		return nil, errors.New(message)
	}
	return output, nil
}

func dockerRows[T any](ctx context.Context, args ...string) ([]T, error) {
	output, err := runDocker(ctx, append(args, "--format", "{{json .}}")...)
	if err != nil {
		return nil, err
	}
	rows := []T{}
	decoder := json.NewDecoder(bytes.NewReader(output))
	for {
		var row T
		err = decoder.Decode(&row)
		if err == io.EOF {
			return rows, nil
		}
		if err != nil {
			return nil, err
		}
		rows = append(rows, row)
	}
}

func dockerURL(contextName, action, id string) string {
	return "/api/docker?" + url.Values{"context": {contextName}, "action": {action}, "id": {id}}.Encode()
}

func dockerButton(label, contextName, action, id, prompt string) wbui.Node {
	expr := wbui.Send(dockerReceiver, "post: "+dockerURL(contextName, action, id)+" apply: inner")
	if prompt != "" {
		expr = wbui.Confirm(dockerReceiver, prompt, expr)
	}
	return wbui.Button(label, expr)
}

func renderDocker(ctx context.Context, selected, notice string) wbui.Node {
	if _, err := exec.LookPath("docker"); err != nil {
		return wbui.Text("docker not installed")
	}
	contexts, err := dockerRows[dockerContext](ctx, "context", "ls")
	if err != nil {
		return wbui.AlertBanner(err.Error())
	}
	if selected != "" {
		found := false
		for _, item := range contexts {
			if item.Name == selected {
				found = true
				break
			}
		}
		if !found {
			return wbui.AlertBanner("Unknown Docker context: " + selected)
		}
	} else {
		for _, item := range contexts {
			if item.Current {
				selected = item.Name
			}
		}
	}
	var contextButtons []wbui.Node
	endpoint := ""
	for _, item := range contexts {
		label := item.Name
		if item.Name == selected {
			label += " (selected)"
			endpoint = item.DockerEndpoint
		}
		contextButtons = append(contextButtons, wbui.Button(label, wbui.GetApply(dockerReceiver, dockerURL(item.Name, "", ""), "inner")))
	}
	header := wbui.VBox(wbui.BevelBox("Docker agents", wbui.HBox(contextButtons...), wbui.Readout(endpoint, true)),
		wbui.HBox(wbui.Button("Refresh", wbui.GetApply(dockerReceiver, dockerURL(selected, "", ""), "inner")),
			dockerButton("Prune", selected, "prune", "", "Prune stopped containers, unused networks, dangling images and build cache on "+selected+"?")))
	parts := []wbui.Node{header}
	if notice != "" {
		parts = append(parts, wbui.Readout(notice, true))
	}
	containers, err := dockerRows[dockerContainer](ctx, "--context", selected, "container", "ls", "--all", "--no-trunc", "--size")
	if err != nil {
		return wbui.VBox(append(parts, wbui.AlertBanner("Docker unavailable: "+err.Error()))...)
	}
	images, err := dockerRows[dockerImage](ctx, "--context", selected, "image", "ls", "--no-trunc")
	if err != nil {
		return wbui.VBox(append(parts, wbui.AlertBanner(err.Error()))...)
	}
	statsByID := make(map[string]dockerStats)
	if len(containers) > 0 {
		stats, statsErr := dockerRows[dockerStats](ctx, "--context", selected, "stats", "--all", "--no-stream", "--no-trunc")
		if statsErr != nil {
			parts = append(parts, wbui.AlertBanner("Resource statistics unavailable: "+statsErr.Error()))
		} else {
			for _, item := range stats {
				statsByID[item.ID] = item
			}
		}
	}
	var containerRows, imageRows [][]wbui.Node
	for _, item := range containers {
		action, label, prompt := "start", "Start", ""
		if item.State == "running" || item.State == "restarting" {
			action, label, prompt = "stop", "Stop", "Stop container "+item.Names+" on "+selected+"?"
		}
		control := dockerButton(label, selected, action, item.ID, prompt)
		if item.State == "paused" {
			control = wbui.Text("Paused")
		}
		cpu, memory, memoryPercent := "Unavailable", "Unavailable", "Unavailable"
		if stats, ok := statsByID[item.ID]; ok {
			cpu, memory, memoryPercent = stats.CPUPerc, stats.MemUsage, stats.MemPerc
		}
		if item.State == "exited" || item.State == "created" || item.State == "dead" {
			cpu, memory, memoryPercent = "—", "—", "—"
		}
		containerRows = append(containerRows, []wbui.Node{wbui.Text(item.Names), wbui.Text(item.Image), wbui.Text(item.State), wbui.Text(item.Status),
			wbui.Text(cpu), wbui.Text(memory), wbui.Text(memoryPercent), wbui.Text(item.Size), control})
	}
	for _, item := range images {
		name := item.Repository + ":" + item.Tag
		shortID := strings.TrimPrefix(item.ID, "sha256:")
		if len(shortID) > 12 {
			shortID = shortID[:12]
		}
		imageRows = append(imageRows, []wbui.Node{wbui.Text(name), wbui.Text(shortID), wbui.Text(item.Size),
			dockerButton("Remove", selected, "remove-image", item.ID, "Remove image "+name+" on "+selected+"?")})
	}
	containerPanel := wbui.ListviewNodes([]string{"Container", "Image", "State", "Status", "CPU", "RAM used / limit", "RAM %", "Disk", "Action"}, containerRows)
	containerPanel = wbui.VBox(containerPanel, wbui.Readout("Disk shows the writable layer, with the image and writable layer combined in parentheses. Volume storage is accounted separately. Use Refresh to update usage.", false))
	if len(containerRows) == 0 {
		containerPanel = wbui.Readout("No containers", true)
	}
	imagePanel := wbui.ListviewNodes([]string{"Image", "ID", "Image size", "Action"}, imageRows)
	if len(imageRows) == 0 {
		imagePanel = wbui.Readout("No images", true)
	}
	parts = append(parts, wbui.Tabs("wb-docker-tabs",
		wbui.Tab{Key: "containers", Label: fmt.Sprintf("Containers (%d)", len(containers)), Content: containerPanel},
		wbui.Tab{Key: "images", Label: fmt.Sprintf("Images (%d)", len(images)), Content: imagePanel}))
	return wbui.VBox(parts...)
}

var dockerIDPattern = regexp.MustCompile(`^(sha256:)?[a-f0-9]{12,64}$`)

func dockerActionArgs(contextName, action, id string) ([]string, error) {
	args := []string{"--context", contextName}
	switch action {
	case "start", "stop":
		if !dockerIDPattern.MatchString(id) {
			return nil, errors.New("invalid container ID")
		}
		return append(args, "container", action, id), nil
	case "remove-image":
		if !dockerIDPattern.MatchString(id) {
			return nil, errors.New("invalid image ID")
		}
		return append(args, "image", "rm", id), nil
	case "prune":
		return append(args, "system", "prune", "--force"), nil
	default:
		return nil, errors.New("unsupported Docker action")
	}
}

func dockerHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		http.Error(w, "method not allowed", 405)
		return
	}
	sess := sessionFromRequest(r)
	if sess == nil || sess.UID != strconv.Itoa(os.Geteuid()) {
		http.Error(w, "forbidden", 403)
		return
	}
	selected := r.URL.Query().Get("context")
	notice := ""
	if _, err := exec.LookPath("docker"); err != nil {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, "docker not installed")
		return
	}
	if r.Method == http.MethodPost {
		args, err := dockerActionArgs(selected, r.URL.Query().Get("action"), r.URL.Query().Get("id"))
		if err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		contexts, err := dockerRows[dockerContext](r.Context(), "context", "ls")
		if err != nil {
			http.Error(w, err.Error(), 502)
			return
		}
		found := false
		for _, item := range contexts {
			if item.Name == selected {
				found = true
			}
		}
		if !found {
			http.Error(w, "unknown Docker context", 400)
			return
		}
		output, err := runDocker(r.Context(), args...)
		if err != nil {
			notice = "Action failed: " + err.Error()
		} else {
			notice = "Completed. " + strings.TrimSpace(string(output))
		}
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	fmt.Fprint(w, renderDocker(r.Context(), selected, notice).Render())
}
