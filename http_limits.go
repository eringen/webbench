package main

import (
	"errors"
	"io"
	"net/http"
)

// Read the complete body before allowing any mutation. LimitReader alone would
// accept a truncated command or file as if it were the complete request.
func readRequestBody(w http.ResponseWriter, r *http.Request, limit int64) ([]byte, bool) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, limit))
	if err != nil {
		writeBodyReadError(w, err)
		return nil, false
	}
	return body, true
}

func writeBodyReadError(w http.ResponseWriter, err error) {
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		http.Error(w, "request body too large", http.StatusRequestEntityTooLarge)
		return
	}
	http.Error(w, "could not read complete request body", http.StatusBadRequest)
}
