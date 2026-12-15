package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestResumeAfterPartialCommit(t *testing.T) {
	payload := bytes.Repeat([]byte{3, 1, 9, 2}, chunkSize/4+17)
	digest := sha256.Sum256(payload)
	sha := hex.EncodeToString(digest[:])
	const partial = 256 << 10
	step := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		in, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
			w.WriteHeader(500)
			return
		}
		header := r.Header.Get("Content-Range")
		expected := func(start, end int) bool {
			return header == fmt.Sprintf("bytes %d-%d/%d", start, end-1, len(payload)) &&
				bytes.Equal(in, payload[start:end])
		}
		step++
		switch step {
		case 1:
			if !expected(0, chunkSize) {
				t.Error("wrong first chunk")
			}
			w.WriteHeader(503)
		case 2:
			if header != fmt.Sprintf("bytes */%d", len(payload)) || len(in) != 0 {
				t.Error("missing status request")
			}
			w.Header().Set("Range", fmt.Sprintf("bytes=0-%d", partial-1))
			w.WriteHeader(308)
		case 3:
			if !expected(partial, chunkSize) {
				t.Error("wrong resumed range")
			}
			w.Header().Set("Range", fmt.Sprintf("bytes=0-%d", chunkSize-1))
			w.WriteHeader(308)
		case 4:
			if !expected(chunkSize, len(payload)) {
				t.Error("wrong last chunk")
			}
			w.WriteHeader(200)
		default:
			t.Error("unexpected upload request")
			w.WriteHeader(400)
		}
	}))
	defer server.Close()
	b := backing{http: server.Client()}
	got, err := b.sendChunks(context.Background(), server.URL, "data", sha, int64(len(payload)), bytes.NewReader(payload))
	if err != nil || got != sha || step != 4 {
		t.Fatalf("unexpected resume result: %v, step %d", err, step)
	}
}

func TestMismatchedHashNeverCommits(t *testing.T) {
	b := backing{}
	_, err := b.sendChunks(context.Background(), "http://will-not-be-used", "data", "other", 3, bytes.NewReader([]byte("abc")))
	if err != errConflict {
		t.Fatal("wrong digest should stop before sending final chunk")
	}
}

func TestRepositoryDeletionAndTraversalDenied(t *testing.T) {
	b := backing{requests: make(chan struct{}, 5)}
	for _, item := range []struct {
		method, path string
		code         int
	}{
		{"DELETE", "/data/" + fmt.Sprintf("%064d", 0), 403},
		{"DELETE", "/", 404},
		{"GET", "/../../config", 404},
		{"GET", "/data/xx", 404},
		{"GET", "/file-457", 404},
	} {
		response := httptest.NewRecorder()
		b.ServeHTTP(response, httptest.NewRequest(item.method, item.path, nil))
		if response.Code != item.code {
			t.Errorf("%s %s status %d", item.method, item.path, response.Code)
		}
	}
}
