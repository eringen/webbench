package main

import (
	"bytes"
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"

	"webbench/pkg/wbui"
)

const sshReceiver = "wb-ssh-content"

var (
	sshSafeNameRe = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,63}$`)
	sshAuthKeysMu sync.Mutex
)

type sshKeyEntry struct {
	Name        string
	Group       string
	KeyType     string
	Comment     string
	Fingerprint string
	PublicKey   string
	PrivPath    string
	PubPath     string
	RelID       string // "name" for General or "group/name" for grouped keys
	HasPrivate  bool
	ModTime     string
}

type sshAuthKeyEntry struct {
	Index       int
	KeyType     string
	Comment     string
	Fingerprint string
	RawLine     string
}

type sshViewState struct {
	Tab         string
	FilterGroup string
	InspectID   string
	Notice      string
	Error       string
	Output      string
}

func newSSHManagerApp() *wbui.App {
	return &wbui.App{
		ID:      "sshman",
		Name:    "SSH Manager",
		Icon:    "prefs",
		Width:   820,
		Height:  560,
		Comment: "Manage SSH keys, groups, public keys, authorized_keys & sshd service",
		Render: func(r *http.Request) wbui.Node {
			st := sshViewState{
				Tab:         r.URL.Query().Get("tab"),
				FilterGroup: r.URL.Query().Get("group"),
				InspectID:   r.URL.Query().Get("inspect"),
			}
			return wbui.Receiver(sshReceiver, renderSSHManager(r.Context(), st))
		},
		Views: map[string]func(r *http.Request) wbui.Node{
			"view": func(r *http.Request) wbui.Node {
				st := sshViewState{
					Tab:         r.URL.Query().Get("tab"),
					FilterGroup: r.URL.Query().Get("group"),
					InspectID:   r.URL.Query().Get("inspect"),
				}
				return renderSSHManager(r.Context(), st)
			},
		},
		Actions: map[string]wbui.ActionFunc{
			"create-key":  sshActionCreateKey,
			"delete-key":  sshActionDeleteKey,
			"authorize":   sshActionAuthorizeKey,
			"add-auth":    sshActionAddAuthorizedKey,
			"remove-auth": sshActionRemoveAuthorizedKey,
			"service":     sshActionService,
		},
	}
}

func sshBaseDir() string {
	if custom := strings.TrimSpace(os.Getenv("WEBBENCH_SSH_TEST_DIR")); custom != "" {
		return filepath.Clean(custom)
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ".ssh"
	}
	return filepath.Join(home, ".ssh")
}

func requireSSHOwner(w http.ResponseWriter, r *http.Request) bool {
	sess := sessionFromRequest(r)
	if sess == nil || sess.UID != strconv.Itoa(os.Geteuid()) {
		w.WriteHeader(http.StatusForbidden)
		return false
	}
	return true
}

func validateSSHName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if !sshSafeNameRe.MatchString(name) || name == "." || name == ".." {
		return "", errors.New("name must be 1-64 characters using letters, digits, '.', '_', or '-'")
	}
	return name, nil
}

func normalizeSSHGroup(group string) (string, error) {
	group = strings.TrimSpace(group)
	if group == "" || strings.EqualFold(group, "general") {
		return "", nil
	}
	if !sshSafeNameRe.MatchString(group) {
		return "", errors.New("group must be 1-64 characters using letters, digits, '.', '_', or '-'")
	}
	return group, nil
}

func generateSSHKeyPair(keyType, comment, passphrase string) (privPEM []byte, pubAuthorized []byte, fingerprint string, err error) {
	var privKey crypto.PrivateKey
	var pubSigner any

	switch keyType {
	case "ed25519", "":
		pub, priv, genErr := ed25519.GenerateKey(rand.Reader)
		if genErr != nil {
			return nil, nil, "", genErr
		}
		privKey = priv
		pubSigner = pub
	case "ecdsa-256":
		priv, genErr := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if genErr != nil {
			return nil, nil, "", genErr
		}
		privKey = priv
		pubSigner = &priv.PublicKey
	case "ecdsa-384":
		priv, genErr := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
		if genErr != nil {
			return nil, nil, "", genErr
		}
		privKey = priv
		pubSigner = &priv.PublicKey
	case "ecdsa-521":
		priv, genErr := ecdsa.GenerateKey(elliptic.P521(), rand.Reader)
		if genErr != nil {
			return nil, nil, "", genErr
		}
		privKey = priv
		pubSigner = &priv.PublicKey
	case "rsa-2048":
		priv, genErr := rsa.GenerateKey(rand.Reader, 2048)
		if genErr != nil {
			return nil, nil, "", genErr
		}
		privKey = priv
		pubSigner = &priv.PublicKey
	case "rsa-4096":
		priv, genErr := rsa.GenerateKey(rand.Reader, 4096)
		if genErr != nil {
			return nil, nil, "", genErr
		}
		privKey = priv
		pubSigner = &priv.PublicKey
	default:
		return nil, nil, "", fmt.Errorf("unsupported key type %q", keyType)
	}

	comment = strings.TrimSpace(strings.NewReplacer("\r", " ", "\n", " ").Replace(comment))
	var block *pem.Block
	if passphrase != "" {
		block, err = ssh.MarshalPrivateKeyWithPassphrase(privKey, comment, []byte(passphrase))
	} else {
		block, err = ssh.MarshalPrivateKey(privKey, comment)
	}
	if err != nil {
		return nil, nil, "", err
	}
	privPEM = pem.EncodeToMemory(block)

	sshPub, err := ssh.NewPublicKey(pubSigner)
	if err != nil {
		return nil, nil, "", err
	}
	pubLine := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(sshPub)))
	if comment != "" {
		pubLine += " " + comment
	}
	pubAuthorized = []byte(pubLine + "\n")
	fingerprint = ssh.FingerprintSHA256(sshPub)
	return privPEM, pubAuthorized, fingerprint, nil
}

func scanSSHKeysInDir(dir, group string) []sshKeyEntry {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var keys []sshKeyEntry
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".pub") {
			continue
		}
		pubPath := filepath.Join(dir, e.Name())
		raw, err := os.ReadFile(pubPath)
		if err != nil {
			continue
		}
		pubStr := strings.TrimSpace(string(raw))
		pubKey, comment, _, _, err := ssh.ParseAuthorizedKey(raw)
		keyType, fp := "unknown", "-"
		if err == nil && pubKey != nil {
			keyType = pubKey.Type()
			fp = ssh.FingerprintSHA256(pubKey)
		}
		baseName := strings.TrimSuffix(e.Name(), ".pub")
		privPath := filepath.Join(dir, baseName)
		relID := baseName
		groupLabel := "General"
		if group != "" {
			relID = group + "/" + baseName
			groupLabel = group
		}
		mod := "-"
		if info, err := e.Info(); err == nil {
			mod = info.ModTime().Format("2006-01-02 15:04")
		}
		keys = append(keys, sshKeyEntry{
			Name:        baseName,
			Group:       groupLabel,
			KeyType:     keyType,
			Comment:     strings.TrimSpace(comment),
			Fingerprint: fp,
			PublicKey:   pubStr,
			PrivPath:    privPath,
			PubPath:     pubPath,
			RelID:       relID,
			HasPrivate:  fileExists(privPath),
			ModTime:     mod,
		})
	}
	return keys
}

func listAllSSHKeys() ([]sshKeyEntry, []string) {
	base := sshBaseDir()
	keys := scanSSHKeysInDir(base, "")
	groupSet := map[string]bool{"General": true}

	groupsRoot := filepath.Join(base, "groups")
	if entries, err := os.ReadDir(groupsRoot); err == nil {
		for _, e := range entries {
			if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
				continue
			}
			gName := e.Name()
			groupSet[gName] = true
			keys = append(keys, scanSSHKeysInDir(filepath.Join(groupsRoot, gName), gName)...)
		}
	}

	sort.Slice(keys, func(i, j int) bool {
		if keys[i].Group != keys[j].Group {
			if keys[i].Group == "General" {
				return true
			}
			if keys[j].Group == "General" {
				return false
			}
			return keys[i].Group < keys[j].Group
		}
		return keys[i].Name < keys[j].Name
	})

	groups := make([]string, 0, len(groupSet))
	for g := range groupSet {
		groups = append(groups, g)
	}
	sort.Slice(groups, func(i, j int) bool {
		if groups[i] == "General" {
			return true
		}
		if groups[j] == "General" {
			return false
		}
		return groups[i] < groups[j]
	})
	return keys, groups
}

func findSSHKeyByRelID(keys []sshKeyEntry, relID string) *sshKeyEntry {
	for i := range keys {
		if keys[i].RelID == relID {
			return &keys[i]
		}
	}
	return nil
}

func resolveSSHKeyPaths(relID string) (privPath, pubPath string, err error) {
	base := sshBaseDir()
	parts := strings.Split(strings.TrimSpace(relID), "/")
	switch len(parts) {
	case 1:
		name, err := validateSSHName(parts[0])
		if err != nil {
			return "", "", err
		}
		priv := filepath.Join(base, name)
		return priv, priv + ".pub", nil
	case 2:
		grp, err := normalizeSSHGroup(parts[0])
		if err != nil || grp == "" {
			return "", "", errors.New("invalid group name")
		}
		name, err := validateSSHName(parts[1])
		if err != nil {
			return "", "", err
		}
		priv := filepath.Join(base, "groups", grp, name)
		return priv, priv + ".pub", nil
	default:
		return "", "", errors.New("invalid key identifier")
	}
}

func listAuthorizedKeys() []sshAuthKeyEntry {
	data, err := os.ReadFile(filepath.Join(sshBaseDir(), "authorized_keys"))
	if err != nil {
		return nil
	}
	var out []sshAuthKeyEntry
	for i, line := range strings.Split(string(data), "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		pub, comment, _, _, err := ssh.ParseAuthorizedKey([]byte(trimmed))
		kType, fp := "unknown", "-"
		if err == nil && pub != nil {
			kType = pub.Type()
			fp = ssh.FingerprintSHA256(pub)
		}
		out = append(out, sshAuthKeyEntry{
			Index:       i,
			KeyType:     kType,
			Comment:     strings.TrimSpace(comment),
			Fingerprint: fp,
			RawLine:     trimmed,
		})
	}
	return out
}

func appendAuthorizedKey(pubLine string) error {
	pubLine = strings.TrimSpace(pubLine)
	if pubLine == "" {
		return errors.New("public key is empty")
	}
	if strings.ContainsAny(pubLine, "\r\n") {
		return errors.New("public key must be a single line")
	}
	pubKey, comment, options, rest, err := ssh.ParseAuthorizedKey([]byte(pubLine))
	if err != nil {
		return fmt.Errorf("invalid OpenSSH public key: %w", err)
	}
	if len(options) > 0 {
		return errors.New("authorized_keys options are not permitted")
	}
	if len(bytes.TrimSpace(rest)) > 0 {
		return errors.New("only a single OpenSSH public key may be added at a time")
	}
	canonical := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(pubKey)))
	comment = strings.TrimSpace(strings.NewReplacer("\r", " ", "\n", " ").Replace(comment))
	if comment != "" {
		canonical += " " + comment
	}

	sshAuthKeysMu.Lock()
	defer sshAuthKeysMu.Unlock()

	base := sshBaseDir()
	if err := os.MkdirAll(base, 0700); err != nil {
		return err
	}
	akPath := filepath.Join(base, "authorized_keys")
	if info, err := os.Lstat(akPath); err == nil && !info.Mode().IsRegular() {
		return errors.New("authorized_keys must be a regular file")
	}
	existing, _ := os.ReadFile(akPath)
	for _, line := range strings.Split(string(existing), "\n") {
		if strings.TrimSpace(line) == canonical || strings.TrimSpace(line) == pubLine {
			return errors.New("key is already present in authorized_keys")
		}
	}
	var buf bytes.Buffer
	buf.Write(existing)
	if len(existing) > 0 && !bytes.HasSuffix(existing, []byte("\n")) {
		buf.WriteByte('\n')
	}
	buf.WriteString(canonical + "\n")
	return writeMetadataFile(akPath, buf.Bytes(), 0600)
}

func removeAuthorizedKeyLine(lineIdx int) error {
	sshAuthKeysMu.Lock()
	defer sshAuthKeysMu.Unlock()

	akPath := filepath.Join(sshBaseDir(), "authorized_keys")
	if info, err := os.Lstat(akPath); err == nil && !info.Mode().IsRegular() {
		return errors.New("authorized_keys must be a regular file")
	}
	data, err := os.ReadFile(akPath)
	if err != nil {
		return err
	}
	lines := strings.Split(string(data), "\n")
	if lineIdx < 0 || lineIdx >= len(lines) {
		return errors.New("invalid authorized_keys entry")
	}
	lines = append(lines[:lineIdx], lines[lineIdx+1:]...)
	out := strings.TrimRight(strings.Join(lines, "\n"), "\n")
	if out != "" {
		out += "\n"
	}
	return writeMetadataFile(akPath, []byte(out), 0600)
}

// ---------- SSH Service Status & Sudo Activation ----------

func detectSSHServiceStatus(ctx context.Context) string {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	if runtime.GOOS == "darwin" {
		if out, err := exec.CommandContext(ctx, "pgrep", "-x", "sshd").Output(); err == nil && strings.TrimSpace(string(out)) != "" {
			return "Running (sshd active on macOS)"
		}
		return "Idle / On-Demand (macOS launchd com.openssh.sshd)"
	}
	if _, err := exec.LookPath("systemctl"); err == nil {
		for _, unit := range []string{"sshd", "ssh"} {
			out, err := exec.CommandContext(ctx, "systemctl", "is-active", unit).Output()
			state := strings.TrimSpace(string(out))
			if err == nil && state != "" {
				return fmt.Sprintf("%s (%s.service)", state, unit)
			}
			if state == "inactive" || state == "failed" {
				return fmt.Sprintf("%s (%s.service)", state, unit)
			}
		}
	}
	if out, err := exec.CommandContext(ctx, "pgrep", "-x", "sshd").Output(); err == nil && strings.TrimSpace(string(out)) != "" {
		return "Running (sshd process detected)"
	}
	return "Unknown / Not running"
}

func sshServiceCommandArgs(goos, action string, hasSystemctl bool) ([]string, error) {
	switch action {
	case "restart", "reload", "start", "stop", "status":
	default:
		return nil, fmt.Errorf("unsupported SSH service action %q", action)
	}
	if goos == "darwin" {
		switch action {
		case "restart", "reload":
			return []string{"launchctl", "kickstart", "-k", "system/com.openssh.sshd"}, nil
		case "start":
			return []string{"systemsetup", "-setremotelogin", "on"}, nil
		case "stop":
			return []string{"systemsetup", "-setremotelogin", "off"}, nil
		case "status":
			return []string{"systemsetup", "-getremotelogin"}, nil
		}
	}
	if hasSystemctl {
		unit := "sshd"
		if out, _ := exec.Command("systemctl", "list-unit-files", "ssh.service").Output(); strings.Contains(string(out), "ssh.service") {
			if out2, _ := exec.Command("systemctl", "list-unit-files", "sshd.service").Output(); !strings.Contains(string(out2), "sshd.service") {
				unit = "ssh"
			}
		}
		return []string{"systemctl", action, unit}, nil
	}
	return []string{"service", "ssh", action}, nil
}

func runSudoSSHService(ctx context.Context, action, password string) (string, error) {
	if _, err := exec.LookPath("sudo"); err != nil {
		return "", errors.New("sudo not found on PATH")
	}
	_, sysErr := exec.LookPath("systemctl")
	serviceArgs, err := sshServiceCommandArgs(runtime.GOOS, action, sysErr == nil)
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	// -k forces fresh auth when a password is supplied; -S reads from stdin; -p "" suppresses prompt text.
	sudoArgs := []string{"-k", "-S", "-p", "", "--"}
	if password == "" {
		sudoArgs = []string{"-n", "--"}
	}
	sudoArgs = append(sudoArgs, serviceArgs...)
	cmd := exec.CommandContext(ctx, "sudo", sudoArgs...)
	if password != "" {
		cmd.Stdin = strings.NewReader(password + "\n")
	}
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	err = cmd.Run()
	if ctx.Err() != nil {
		return strings.TrimSpace(out.String()), fmt.Errorf("sudo command timed out: %w", ctx.Err())
	}
	return strings.TrimSpace(out.String()), err
}

// ---------- Action Handlers ----------

func sshActionCreateKey(w http.ResponseWriter, r *http.Request) wbui.Node {
	if !requireSSHOwner(w, r) {
		return wbui.AlertBanner("Forbidden: owner session required")
	}
	st := sshViewState{Tab: "create"}
	name, err := validateSSHName(r.FormValue("name"))
	if err != nil {
		st.Error = "Key name error: " + err.Error()
		return renderSSHManager(r.Context(), st)
	}
	group, err := normalizeSSHGroup(r.FormValue("group"))
	if err != nil {
		st.Error = "Group error: " + err.Error()
		return renderSSHManager(r.Context(), st)
	}
	keyType := orDefault(r.FormValue("key_type"), "ed25519")
	comment := strings.TrimSpace(r.FormValue("comment"))
	if comment == "" {
		host, _ := os.Hostname()
		comment = name + "@" + orDefault(host, "webbench")
	}
	passphrase := r.FormValue("passphrase")

	targetDir := sshBaseDir()
	relID := name
	if group != "" {
		targetDir = filepath.Join(targetDir, "groups", group)
		relID = group + "/" + name
	}
	if err := os.MkdirAll(targetDir, 0700); err != nil {
		st.Error = "Failed to create SSH directory: " + err.Error()
		return renderSSHManager(r.Context(), st)
	}
	privPath := filepath.Join(targetDir, name)
	pubPath := privPath + ".pub"
	if fileExists(privPath) || fileExists(pubPath) {
		st.Error = fmt.Sprintf("Key %q already exists in this group", name)
		return renderSSHManager(r.Context(), st)
	}

	privPEM, pubAuth, fp, err := generateSSHKeyPair(keyType, comment, passphrase)
	if err != nil {
		st.Error = "Key generation failed: " + err.Error()
		return renderSSHManager(r.Context(), st)
	}
	privFile, err := os.OpenFile(privPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		st.Error = "Failed to write private key: " + err.Error()
		return renderSSHManager(r.Context(), st)
	}
	if _, err := privFile.Write(privPEM); err != nil {
		_ = privFile.Close()
		_ = os.Remove(privPath)
		st.Error = "Failed to write private key: " + err.Error()
		return renderSSHManager(r.Context(), st)
	}
	if err := privFile.Close(); err != nil {
		_ = os.Remove(privPath)
		st.Error = "Failed to write private key: " + err.Error()
		return renderSSHManager(r.Context(), st)
	}
	pubFile, err := os.OpenFile(pubPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0644)
	if err != nil {
		_ = os.Remove(privPath)
		st.Error = "Failed to write public key: " + err.Error()
		return renderSSHManager(r.Context(), st)
	}
	if _, err := pubFile.Write(pubAuth); err != nil {
		_ = pubFile.Close()
		_ = os.Remove(privPath)
		_ = os.Remove(pubPath)
		st.Error = "Failed to write public key: " + err.Error()
		return renderSSHManager(r.Context(), st)
	}
	if err := pubFile.Close(); err != nil {
		_ = os.Remove(privPath)
		_ = os.Remove(pubPath)
		st.Error = "Failed to write public key: " + err.Error()
		return renderSSHManager(r.Context(), st)
	}

	st.Tab = "keys"
	st.InspectID = relID
	st.Notice = fmt.Sprintf("Created %s key %s (%s)", keyType, relID, fp)
	wbui.SetTrigger(w, "status text: Generated SSH key "+wbui.SanitizeTriggerArg(name))
	return renderSSHManager(r.Context(), st)
}

func sshActionDeleteKey(w http.ResponseWriter, r *http.Request) wbui.Node {
	if !requireSSHOwner(w, r) {
		return wbui.AlertBanner("Forbidden: owner session required")
	}
	relID := r.URL.Query().Get("id")
	st := sshViewState{Tab: "keys", FilterGroup: r.URL.Query().Get("group")}
	privPath, pubPath, err := resolveSSHKeyPaths(relID)
	if err != nil {
		st.Error = err.Error()
		return renderSSHManager(r.Context(), st)
	}
	_ = os.Remove(privPath)
	if err := os.Remove(pubPath); err != nil && !os.IsNotExist(err) {
		st.Error = "Failed to remove key: " + err.Error()
		return renderSSHManager(r.Context(), st)
	}
	st.Notice = "Deleted SSH key " + relID
	wbui.SetTrigger(w, "status text: Deleted SSH key "+wbui.SanitizeTriggerArg(relID))
	return renderSSHManager(r.Context(), st)
}

func sshActionAuthorizeKey(w http.ResponseWriter, r *http.Request) wbui.Node {
	if !requireSSHOwner(w, r) {
		return wbui.AlertBanner("Forbidden: owner session required")
	}
	relID := r.URL.Query().Get("id")
	st := sshViewState{Tab: "keys", FilterGroup: r.URL.Query().Get("group"), InspectID: relID}
	_, pubPath, err := resolveSSHKeyPaths(relID)
	if err != nil {
		st.Error = err.Error()
		return renderSSHManager(r.Context(), st)
	}
	raw, err := os.ReadFile(pubPath)
	if err != nil {
		st.Error = "Could not read public key: " + err.Error()
		return renderSSHManager(r.Context(), st)
	}
	if err := appendAuthorizedKey(string(raw)); err != nil {
		st.Error = err.Error()
		return renderSSHManager(r.Context(), st)
	}
	st.Notice = "Added " + relID + " to authorized_keys."
	return renderSSHManager(r.Context(), st)
}

func sshActionAddAuthorizedKey(w http.ResponseWriter, r *http.Request) wbui.Node {
	if !requireSSHOwner(w, r) {
		return wbui.AlertBanner("Forbidden: owner session required")
	}
	st := sshViewState{Tab: "authorized"}
	pubkey := strings.ReplaceAll(r.FormValue("pubkey"), "\r\n", "\n")
	if err := appendAuthorizedKey(pubkey); err != nil {
		st.Error = err.Error()
		return renderSSHManager(r.Context(), st)
	}
	st.Notice = "Added public key to authorized_keys."
	return renderSSHManager(r.Context(), st)
}

func sshActionRemoveAuthorizedKey(w http.ResponseWriter, r *http.Request) wbui.Node {
	if !requireSSHOwner(w, r) {
		return wbui.AlertBanner("Forbidden: owner session required")
	}
	st := sshViewState{Tab: "authorized"}
	idx, err := strconv.Atoi(r.URL.Query().Get("idx"))
	if err != nil {
		st.Error = "Invalid key index"
		return renderSSHManager(r.Context(), st)
	}
	if err := removeAuthorizedKeyLine(idx); err != nil {
		st.Error = err.Error()
		return renderSSHManager(r.Context(), st)
	}
	st.Notice = "Removed entry from authorized_keys."
	return renderSSHManager(r.Context(), st)
}

func sshActionService(w http.ResponseWriter, r *http.Request) wbui.Node {
	if !requireSSHOwner(w, r) {
		return wbui.AlertBanner("Forbidden: owner session required")
	}
	action := orDefault(r.FormValue("action"), "restart")
	password := r.FormValue("sudo_password")
	st := sshViewState{Tab: "service"}
	out, err := runSudoSSHService(r.Context(), action, password)
	st.Output = out
	if err != nil {
		st.Error = fmt.Sprintf("SSH %s failed: %v", action, err)
	} else {
		st.Notice = fmt.Sprintf("SSH service %s completed via sudo.", action)
		wbui.SetTrigger(w, "status text: SSH service "+wbui.SanitizeTriggerArg(action)+" completed")
	}
	return renderSSHManager(r.Context(), st)
}

// ---------- UI Rendering (pkg/wbui — AmigaOS 3.1 Consistent) ----------

func sshViewURL(tab, group, inspect string) string {
	q := url.Values{}
	if tab != "" {
		q.Set("tab", tab)
	}
	if group != "" {
		q.Set("group", group)
	}
	if inspect != "" {
		q.Set("inspect", inspect)
	}
	return "/api/apps/sshman/view?" + q.Encode()
}

func renderSSHManager(ctx context.Context, st sshViewState) wbui.Node {
	allKeys, groups := listAllSSHKeys()
	authKeys := listAuthorizedKeys()
	svcStatus := detectSSHServiceStatus(ctx)

	var topParts []wbui.Node
	if st.Error != "" {
		topParts = append(topParts, wbui.AlertBanner(st.Error))
	} else if st.Notice != "" {
		topParts = append(topParts, wbui.Readout(st.Notice, true))
	}

	// --- Tab 1: Keys & Public Key Viewer ---
	var groupButtons []wbui.Node
	allLabel := fmt.Sprintf("All (%d)", len(allKeys))
	if st.FilterGroup == "" {
		allLabel += " *"
	}
	groupButtons = append(groupButtons, wbui.Button(allLabel, wbui.GetApply(sshReceiver, sshViewURL("keys", "", st.InspectID), "inner")))
	for _, g := range groups {
		lbl := g
		if st.FilterGroup == g {
			lbl += " *"
		}
		groupButtons = append(groupButtons, wbui.Button(lbl, wbui.GetApply(sshReceiver, sshViewURL("keys", g, st.InspectID), "inner")))
	}

	var keyRows [][]wbui.Node
	for _, k := range allKeys {
		if st.FilterGroup != "" && k.Group != st.FilterGroup {
			continue
		}
		encID := url.QueryEscape(k.RelID)
		encGrp := url.QueryEscape(st.FilterGroup)
		actions := wbui.HBox(
			wbui.Button("Public Key", wbui.GetApply(sshReceiver, sshViewURL("keys", st.FilterGroup, k.RelID), "inner")),
			wbui.Button("Authorize", wbui.Confirm(sshReceiver, "Add "+k.RelID+" to authorized_keys?", wbui.Send(sshReceiver, fmt.Sprintf("post: /api/apps/sshman/authorize?id=%s&group=%s apply: inner", encID, encGrp)))),
			wbui.Button("Delete", wbui.Confirm(sshReceiver, "Delete SSH key "+k.RelID+" (private and public files)?", wbui.Send(sshReceiver, fmt.Sprintf("post: /api/apps/sshman/delete-key?id=%s&group=%s apply: inner", encID, encGrp)))),
		)
		keyRows = append(keyRows, []wbui.Node{
			wbui.Text(k.Group),
			wbui.Text(k.Name),
			wbui.Text(k.KeyType),
			wbui.Text(orDefault(k.Comment, "-")),
			actions,
		})
	}
	var keysList wbui.Node = wbui.Readout("No SSH keys found in "+sshBaseDir()+". Use the Create Key tab to generate one.", true)
	if len(keyRows) > 0 {
		keysList = wbui.ListviewNodes([]string{"Group", "Name", "Type", "Comment", "Actions"}, keyRows)
	}

	keysParts := []wbui.Node{
		wbui.BevelBox("Key Groups ("+sshBaseDir()+")", wbui.HBox(groupButtons...)),
		wbui.BevelBox(fmt.Sprintf("SSH Keys (%d)", len(keyRows)), keysList),
	}
	if inspected := findSSHKeyByRelID(allKeys, st.InspectID); inspected != nil {
		privNote := inspected.PrivPath
		if !inspected.HasPrivate {
			privNote = "(public key only)"
		}
		keysParts = append(keysParts, wbui.BevelBox("Public Key Inspector: "+inspected.RelID,
			wbui.Field("Fingerprint", wbui.Readout(inspected.Fingerprint, true)),
			wbui.Field("Type / Group", wbui.Readout(inspected.KeyType+"  |  Group: "+inspected.Group, true)),
			wbui.Field("Private Key", wbui.Readout(privNote, true)),
			wbui.Raw(`<pre class="wb-doc-view">`+htmlEscape(inspected.PublicKey)+`</pre>`),
		))
	} else {
		keysParts = append(keysParts, wbui.Readout("Select 'Public Key' on any key above to inspect its SHA256 fingerprint and OpenSSH public key.", false))
	}

	// --- Tab 2: Create Key ---
	host, _ := os.Hostname()
	defaultComment := "webbench@" + orDefault(host, "host")
	createTab := wbui.Form("ssh-create-form",
		wbui.BevelBox("Generate New SSH Key Pair (Pure-Go OpenSSH Format)",
			wbui.Field("Key Name", wbui.StringInput("ssh-name", "name", "id_ed25519_custom", "e.g. id_ed25519_work")),
			wbui.Field("Group", wbui.StringInput("ssh-group", "group", "General", "General, work, personal, servers...")),
			wbui.Field("Key Type", wbui.Cycle("ssh-type", "key_type", []string{"ed25519", "ecdsa-256", "ecdsa-384", "ecdsa-521", "rsa-4096", "rsa-2048"}, "ed25519")),
			wbui.Field("Comment", wbui.StringInput("ssh-comment", "comment", defaultComment, "user@host")),
			wbui.Field("Passphrase", wbui.Raw(`<div class="wb-string-wrap"><input class="wb-string" id="ssh-pass" name="passphrase" type="password" placeholder="Optional passphrase (leave blank for none)" autocomplete="new-password"></div>`)),
		),
		wbui.HBox(
			wbui.SubmitButton("Generate SSH Key", sshReceiver, "ssh-create-form", "/api/apps/sshman/create-key"),
		),
		wbui.Readout("Keys in 'General' are saved directly in ~/.ssh/<name>. Named groups are organized under ~/.ssh/groups/<group>/<name> with 0600 private key permissions.", false),
	)

	// --- Tab 3: Authorized Keys ---
	var akRows [][]wbui.Node
	for _, ak := range authKeys {
		akRows = append(akRows, []wbui.Node{
			wbui.Text(ak.KeyType),
			wbui.Text(orDefault(ak.Comment, "-")),
			wbui.Text(ak.Fingerprint),
			wbui.Button("Remove", wbui.Confirm(sshReceiver, "Remove this key from authorized_keys?", wbui.Send(sshReceiver, fmt.Sprintf("post: /api/apps/sshman/remove-auth?idx=%d apply: inner", ak.Index)))),
		})
	}
	var akList wbui.Node = wbui.Readout("No keys in authorized_keys.", true)
	if len(akRows) > 0 {
		akList = wbui.ListviewNodes([]string{"Type", "Comment", "Fingerprint", "Action"}, akRows)
	}
	authTab := wbui.VBox(
		wbui.BevelBox(fmt.Sprintf("Authorized Keys (%d)", len(authKeys)), akList),
		wbui.Form("ssh-auth-form",
			wbui.BevelBox("Add Public Key to authorized_keys",
				wbui.Field("Public Key", wbui.StringInput("ssh-ak-in", "pubkey", "", "ssh-ed25519 AAAA... user@host")),
			),
			wbui.HBox(
				wbui.SubmitButton("Add to authorized_keys", sshReceiver, "ssh-auth-form", "/api/apps/sshman/add-auth"),
			),
		),
	)

	// --- Tab 4: Service & Activation (sudo restart) ---
	svcParts := []wbui.Node{
		wbui.BevelBox("SSH Daemon Status",
			wbui.Field("Platform", wbui.Readout(runtime.GOOS+"/"+runtime.GOARCH, true)),
			wbui.Field("Service Status", wbui.Readout(svcStatus, true)),
		),
		wbui.Form("ssh-svc-form",
			wbui.BevelBox("Activate / Restart SSH Daemon via sudo",
				wbui.Field("Action", wbui.Cycle("ssh-svc-act", "action", []string{"restart", "reload", "start", "stop", "status"}, "restart")),
				wbui.Field("Sudo Password", wbui.Raw(`<div class="wb-string-wrap"><input class="wb-string" id="ssh-sudo-pw" name="sudo_password" type="password" placeholder="Enter sudo password (passed via stdin)" autocomplete="current-password"></div>`)),
			),
			wbui.HBox(
				wbui.Button("Execute via sudo", wbui.Confirm(sshReceiver, "Run the selected SSH service action via sudo?", wbui.Submit(sshReceiver, "ssh-svc-form", "/api/apps/sshman/service"))),
				wbui.Button("Refresh Status", wbui.GetApply(sshReceiver, sshViewURL("service", "", ""), "inner")),
			),
		),
		wbui.Readout("The sudo password is piped only to sudo's stdin (-S) and is never stored, logged, or passed on the command line.", false),
	}
	if st.Output != "" && st.Tab == "service" {
		svcParts = append(svcParts, wbui.BevelBox("Service Output",
			wbui.Raw(`<pre class="wb-doc-view wb-unpacker-output">`+htmlEscape(st.Output)+`</pre>`),
		))
	}

	tabs := wbui.TabsActive("sshman-tabs", st.Tab,
		wbui.Tab{Key: "keys", Label: fmt.Sprintf("Keys (%d)", len(allKeys)), Content: wbui.VBox(keysParts...)},
		wbui.Tab{Key: "create", Label: "Create Key", Content: createTab},
		wbui.Tab{Key: "authorized", Label: fmt.Sprintf("Authorized (%d)", len(authKeys)), Content: authTab},
		wbui.Tab{Key: "service", Label: "Service & Sudo", Content: wbui.VBox(svcParts...)},
	)

	topParts = append(topParts, tabs)
	return wbui.VBox(topParts...)
}
