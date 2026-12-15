package main

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"google.golang.org/api/drive/v3"
)

func TestPackCacheServesTwoRangesWithOneDownload(t *testing.T) {
	content := "abcdefghijklmno"
	sum := sha256.Sum256([]byte(content))
	var count atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		count.Add(1)
		if r.Header.Get("Range") != "" {
			t.Error("prefetch should read the whole encrypted pack")
		}
		_, _ = w.Write([]byte(content))
	}))
	defer server.Close()
	b := backing{http: server.Client(), mediaURL: server.URL + "/"}
	f := &drive.File{Id: "file", Name: hex.EncodeToString(sum[:]), Size: int64(len(content))}
	for _, sample := range []struct{ ranges, value, header string }{
		{"bytes=2-4", "cde", "bytes 2-4/15"},
		{"bytes=5-8", "fghi", "bytes 5-8/15"},
	} {
		request := httptest.NewRequest(http.MethodGet, "/test", nil)
		request.Header.Set("Range", sample.ranges)
		response := httptest.NewRecorder()
		if !b.downloadPack(response, request, f) || response.Code != 206 || response.Body.String() != sample.value ||
			response.Header().Get("Content-Range") != sample.header {
			t.Fatal("invalid cached range")
		}
	}
	if count.Load() != 1 {
		t.Fatalf("expected one Drive GET, saw %d", count.Load())
	}
}
