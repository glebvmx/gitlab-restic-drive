package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/http2"
	"golang.org/x/oauth2"
	"golang.org/x/oauth2/google"
	"google.golang.org/api/drive/v3"
	"google.golang.org/api/googleapi"
	"google.golang.org/api/option"
)

const (
	restV2   = "application/vnd.x.restic.rest.v2"
	folder   = "application/vnd.google-apps.folder"
	metadata = "id,name,size,mimeType,parents,trashed,shared,sha256Checksum"

	maxStreams   = 5
	streamWindow = 1 << 20
)

var (
	hashName     = regexp.MustCompile("^[0-9a-f]{64}$")
	driveID      = regexp.MustCompile("^[a-zA-Z0-9_-]+$")
	startupProbe = regexp.MustCompile("^/file-[0-9]+$")
	errMissing   = errors.New("object missing")
	errConflict  = errors.New("ambiguous or conflicting object")
)

type credentials struct {
	ClientID     string    `json:"client_id"`
	ClientSecret string    `json:"client_secret"`
	RefreshToken string    `json:"refresh_token"`
	AccessToken  string    `json:"access_token"`
	Expiry       time.Time `json:"expiry"`
}

type backing struct {
	api                 *drive.Service
	http                *http.Client
	root, pending       string
	uploadURL, mediaURL string
	foldersMu           sync.Mutex
	folders             map[string]string
	objects             sync.Map
	mutations           objectLocks
	requests            chan struct{}
	packs               packCache
	readAhead           bool
}

type stdio struct{ net.Conn }

func (stdio) Read(b []byte) (int, error)       { return os.Stdin.Read(b) }
func (stdio) Write(b []byte) (int, error)      { return os.Stdout.Write(b) }
func (stdio) Close() error                     { return nil }
func (stdio) LocalAddr() net.Addr              { return &net.UnixAddr{Name: "restic-drive", Net: "unix"} }
func (stdio) RemoteAddr() net.Addr             { return &net.UnixAddr{Name: "restic", Net: "unix"} }
func (stdio) SetDeadline(time.Time) error      { return nil }
func (stdio) SetReadDeadline(time.Time) error  { return nil }
func (stdio) SetWriteDeadline(time.Time) error { return nil }

func start() error {
	if len(os.Args) != 3 || os.Args[1] != "serve" || os.Args[2] != "gdrive:restic" {
		return errors.New("usage: restic-drive serve gdrive:restic")
	}
	root, parent := os.Getenv("GRD_REPO_ID"), os.Getenv("GRD_PARENT_ID")
	pending := os.Getenv("GRD_INTENTS")
	if !driveID.MatchString(root) || !driveID.MatchString(parent) || !filepath.IsAbs(pending) {
		return errors.New("repository folder or intent directory missing")
	}
	if err := os.MkdirAll(pending, 0700); err != nil {
		return errors.New("cannot create intent directory")
	}
	info, err := os.Lstat(pending)
	if err != nil || !info.IsDir() || info.Mode().Perm() != 0700 {
		return errors.New("unsafe intent directory")
	}
	base := "https://www.googleapis.com"
	client := &http.Client{}
	if port := os.Getenv("GRD_DEMO_PORT"); port != "" {
		n, err := strconv.Atoi(port)
		if err != nil || n < 1024 || n > 65535 || root != "demo_repo" ||
			parent != "demo_parent" || os.Getenv("GRD_OAUTH") != "" {
			return errors.New("unsafe emulator configuration")
		}
		base = "http://127.0.0.1:" + strconv.Itoa(n)
	} else {
		var auth credentials
		if err := json.Unmarshal([]byte(os.Getenv("GRD_OAUTH")), &auth); err != nil ||
			auth.ClientID == "" || auth.ClientSecret == "" || auth.RefreshToken == "" {
			return errors.New("invalid OAuth configuration")
		}
		conf := oauth2.Config{ClientID: auth.ClientID, ClientSecret: auth.ClientSecret, Endpoint: google.Endpoint}
		client = conf.Client(context.Background(), &oauth2.Token{AccessToken: auth.AccessToken,
			RefreshToken: auth.RefreshToken, TokenType: "Bearer", Expiry: auth.Expiry})
	}
	client.Timeout = 2 * time.Minute
	client.CheckRedirect = func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }
	svc, err := drive.NewService(context.Background(), option.WithHTTPClient(client),
		option.WithEndpoint(base+"/drive/v3/"))
	if err != nil {
		return errors.New("cannot start Drive client")
	}
	b := &backing{api: svc, http: client, root: root, pending: pending,
		uploadURL: base + "/upload/drive/v3/files",
		mediaURL:  base + "/drive/v3/files/",
		folders:   map[string]string{}, requests: make(chan struct{}, maxStreams),
		readAhead: os.Getenv("GRD_READAHEAD") == "1"}
	// A private folder by ID is the boundary for every request.
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	f, err := b.get(ctx, root)
	cancel()
	if err != nil || f.Trashed || f.Shared || f.MimeType != folder || f.Name != "restic" ||
		len(f.Parents) != 1 || f.Parents[0] != parent {
		return fmt.Errorf("Drive repository folder check failed (HTTP %d)", apiCode(err))
	}
	server := &http2.Server{
		MaxConcurrentStreams:     maxStreams,
		MaxUploadBufferPerStream: streamWindow,
		// Unread bodies on other streams must leave room for the active upload.
		MaxUploadBufferPerConnection: maxStreams * streamWindow,
	}
	server.ServeConn(stdio{}, &http2.ServeConnOpts{Handler: b})
	return nil
}

func main() {
	if err := start(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func apiCode(err error) int {
	var googleErr *googleapi.Error
	if errors.As(err, &googleErr) {
		return googleErr.Code
	}
	return 0
}

func transient(err error) bool {
	if err == nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	s := apiCode(err)
	if s == 403 {
		var googleErr *googleapi.Error
		if errors.As(err, &googleErr) {
			for _, item := range googleErr.Errors {
				if item.Reason == "rateLimitExceeded" || item.Reason == "userRateLimitExceeded" {
					return true
				}
			}
		}
	}
	return s == 0 || s == 408 || s == 429 || s >= 500
}

func retry[T any](ctx context.Context, fn func() (T, error)) (T, error) {
	for attempt := 0; ; attempt++ {
		value, err := fn()
		if attempt == 4 || !transient(err) {
			return value, err
		}
		timer := time.NewTimer(time.Duration(1<<attempt) * 300 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return value, ctx.Err()
		case <-timer.C:
		}
	}
}

func (b *backing) get(ctx context.Context, id string) (*drive.File, error) {
	return retry(ctx, func() (*drive.File, error) { return b.api.Files.Get(id).Fields(metadata).Context(ctx).Do() })
}

func (b *backing) children(ctx context.Context, parent, name string) ([]*drive.File, error) {
	q := fmt.Sprintf("'%s' in parents and trashed = false", parent)
	if name != "" {
		q += fmt.Sprintf(" and name = '%s'", name)
	}
	var files []*drive.File
	token := ""
	for {
		page, err := retry(ctx, func() (*drive.FileList, error) {
			return b.api.Files.List().Q(q).Spaces("drive").PageSize(1000).
				Fields(googleapi.Field("nextPageToken,files(" + metadata + ")")).PageToken(token).Context(ctx).Do()
		})
		if err != nil {
			return nil, err
		}
		files = append(files, page.Files...)
		token = page.NextPageToken
		if token == "" {
			return files, nil
		}
	}
}

func (b *backing) lookup(ctx context.Context, parent, name string, wantFolder bool) (*drive.File, error) {
	items, err := b.children(ctx, parent, name)
	if err != nil {
		return nil, err
	}
	if len(items) == 0 {
		return nil, errMissing
	}
	if len(items) != 1 || (items[0].MimeType == folder) != wantFolder || items[0].Shared ||
		len(items[0].Parents) != 1 || items[0].Parents[0] != parent || items[0].Name != name {
		return nil, errConflict
	}
	return items[0], nil
}

func (b *backing) ensureFolder(ctx context.Context, parent, name string, create bool) (string, error) {
	b.foldersMu.Lock()
	defer b.foldersMu.Unlock()
	key := parent + "/" + name
	if id := b.folders[key]; id != "" {
		return id, nil
	}
	f, err := b.lookup(ctx, parent, name, true)
	if errors.Is(err, errMissing) && create {
		id, path, _, offerErr := b.intent(ctx, parent, name)
		if offerErr != nil {
			return "", offerErr
		}
		f, err = retry(ctx, func() (*drive.File, error) {
			candidate, createErr := b.api.Files.Create(&drive.File{Id: id, Name: name, MimeType: folder, Parents: []string{parent}}).
				Fields(metadata).Context(ctx).Do()
			if apiCode(createErr) == 409 {
				return b.get(ctx, id)
			}
			return candidate, createErr
		})
		if err == nil {
			if f.Name != name || f.MimeType != folder || len(f.Parents) != 1 || f.Parents[0] != parent || f.Shared {
				return "", errConflict
			}
			if err = os.Remove(path); err != nil && !os.IsNotExist(err) {
				return "", err
			}
		}
	}
	if err != nil {
		return "", err
	}
	b.folders[key] = f.Id
	return f.Id, nil
}

func (b *backing) objectParent(ctx context.Context, kind, name string, create bool) (string, error) {
	if kind == "config" {
		return b.root, nil
	}
	parent, err := b.ensureFolder(ctx, b.root, kind, create)
	if err != nil || kind != "data" {
		return parent, err
	}
	return b.ensureFolder(ctx, parent, name[:2], create)
}

type fileInfo struct {
	Name string `json:"name"`
	Size int64  `json:"size"`
}

func (b *backing) list(ctx context.Context, kind string) ([]fileInfo, error) {
	root, err := b.ensureFolder(ctx, b.root, kind, false)
	list := make([]fileInfo, 0)
	if errors.Is(err, errMissing) {
		return list, nil
	}
	if err != nil {
		return nil, err
	}
	children, err := b.children(ctx, root, "")
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	add := func(file *drive.File) error {
		if file.MimeType == folder || file.Shared || !hashName.MatchString(file.Name) || seen[file.Name] {
			return errConflict
		}
		seen[file.Name] = true
		if kind != "locks" && len(file.Parents) == 1 {
			b.objects.Store(file.Parents[0]+"/"+file.Name, file)
		}
		list = append(list, fileInfo{Name: file.Name, Size: file.Size})
		return nil
	}
	if kind != "data" {
		for _, f := range children {
			if err := add(f); err != nil {
				return nil, err
			}
		}
		return list, nil
	}
	prefixes := map[string]bool{}
	for _, f := range children {
		if f.MimeType != folder || f.Shared || len(f.Name) != 2 || !hashName.MatchString(f.Name+strings.Repeat("0", 62)) || prefixes[f.Name] {
			return nil, errConflict
		}
		prefixes[f.Name] = true
	}
	type result struct {
		name  string
		files []*drive.File
		err   error
	}
	pending := make(chan result, len(children))
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	semaphore := make(chan struct{}, 5)
	for _, f := range children {
		go func(f *drive.File) {
			select {
			case semaphore <- struct{}{}:
			case <-ctx.Done():
				pending <- result{err: ctx.Err()}
				return
			}
			defer func() { <-semaphore }()
			files, err := b.children(ctx, f.Id, "")
			pending <- result{name: f.Name, files: files, err: err}
		}(f)
	}
	for range children {
		part := <-pending
		if part.err != nil {
			return nil, part.err
		}
		for _, f := range part.files {
			if !strings.HasPrefix(f.Name, part.name) {
				return nil, errConflict
			}
			if err := add(f); err != nil {
				return nil, err
			}
		}
	}
	return list, nil
}

func responseError(w http.ResponseWriter, err error) {
	code := http.StatusBadGateway
	switch {
	case errors.Is(err, errMissing) || apiCode(err) == 404:
		code = http.StatusNotFound
	case errors.Is(err, errConflict) || apiCode(err) == 409:
		code = http.StatusConflict
	case apiCode(err) == 401 || apiCode(err) == 403:
		code = apiCode(err)
	case apiCode(err) == 416:
		code = http.StatusRequestedRangeNotSatisfiable
	}
	http.Error(w, http.StatusText(code), code)
}

func validKind(kind string) bool {
	switch kind {
	case "data", "keys", "locks", "index", "snapshots":
		return true
	}
	return false
}

func (b *backing) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if startupProbe.MatchString(r.URL.Path) && r.Method == http.MethodGet {
		http.NotFound(w, r)
		return
	}
	if r.URL.Path == "/" && r.URL.Query().Get("create") == "true" && r.Method == http.MethodPost {
		w.WriteHeader(http.StatusOK)
		return
	}
	if r.URL.RawQuery != "" || r.URL.RawPath != "" {
		http.NotFound(w, r)
		return
	}
	ctx := r.Context()
	select {
	case b.requests <- struct{}{}:
	case <-ctx.Done():
		return
	}
	defer func() { <-b.requests }()
	names := strings.Split(strings.TrimPrefix(r.URL.Path, "/"), "/")
	var kind, name string
	switch {
	case r.URL.Path == "/config":
		kind, name = "config", "config"
	case len(names) == 2 && validKind(names[0]):
		kind, name = names[0], names[1]
	default:
		http.NotFound(w, r)
		return
	}
	if name == "" && r.Method == http.MethodGet {
		items, err := b.list(ctx, kind)
		if err != nil {
			responseError(w, err)
			return
		}
		w.Header().Set("Content-Type", restV2)
		_ = json.NewEncoder(w).Encode(items)
		return
	}
	if kind != "config" && !hashName.MatchString(name) {
		http.NotFound(w, r)
		return
	}
	switch r.Method {
	case http.MethodGet, http.MethodHead, http.MethodPost:
	case http.MethodDelete:
		if kind != "locks" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	parent, err := b.objectParent(ctx, kind, name, r.Method == http.MethodPost)
	if err != nil {
		if r.Method == http.MethodDelete && errors.Is(err, errMissing) {
			w.WriteHeader(200)
			return
		}
		responseError(w, err)
		return
	}
	if r.Method == http.MethodPost || r.Method == http.MethodDelete {
		unlock, err := b.mutations.acquire(ctx, parent+"/"+name)
		if err != nil {
			return
		}
		defer unlock()
	}
	var f *drive.File
	if (r.Method == http.MethodGet || r.Method == http.MethodHead) && kind != "locks" {
		cacheKey := parent + "/" + name
		if cached, ok := b.objects.Load(cacheKey); ok {
			f = cached.(*drive.File)
		} else {
			f, err = b.lookup(ctx, parent, name, false)
			if err == nil {
				b.objects.Store(cacheKey, f)
			}
		}
	} else {
		f, err = b.lookup(ctx, parent, name, false)
	}
	if r.Method == http.MethodPost {
		if err != nil && !errors.Is(err, errMissing) {
			responseError(w, err)
			return
		}
		if err := b.save(ctx, parent, kind, name, r.ContentLength, r.Body, f); err != nil {
			responseError(w, err)
			return
		}
		w.WriteHeader(http.StatusOK)
		return
	}
	if r.Method == http.MethodDelete {
		if err == nil {
			_, err = retry(ctx, func() (struct{}, error) { return struct{}{}, b.api.Files.Delete(f.Id).Context(ctx).Do() })
		}
		if err == nil || errors.Is(err, errMissing) || apiCode(err) == 404 {
			w.WriteHeader(http.StatusOK)
			return
		}
	}
	if err != nil {
		responseError(w, err)
		return
	}
	if r.Method == http.MethodHead {
		w.Header().Set("Content-Length", strconv.FormatInt(f.Size, 10))
		w.WriteHeader(http.StatusOK)
		return
	}
	if b.readAhead && kind == "data" && b.downloadPack(w, r, f) {
		return
	}
	b.download(w, r, f)
}

func (b *backing) openMedia(ctx context.Context, id, rangeHeader string) (*http.Response, error) {
	return retry(ctx, func() (*http.Response, error) {
		q, e := http.NewRequestWithContext(ctx, http.MethodGet, b.mediaURL+id+"?alt=media", nil)
		if e != nil {
			return nil, e
		}
		if rangeHeader != "" {
			q.Header.Set("Range", rangeHeader)
		}
		resp, e := b.http.Do(q)
		if e != nil {
			return nil, e
		}
		if resp.StatusCode == 200 || resp.StatusCode == 206 {
			return resp, nil
		}
		e = googleapi.CheckResponse(resp)
		resp.Body.Close()
		return nil, e
	})
}

func (b *backing) download(w http.ResponseWriter, r *http.Request, f *drive.File) {
	rangeHeader := r.Header.Get("Range")
	response, err := b.openMedia(r.Context(), f.Id, rangeHeader)
	if err != nil {
		responseError(w, err)
		return
	}
	defer response.Body.Close()
	if (rangeHeader != "" && rangeHeader != "bytes=0-" && response.StatusCode != 206) ||
		(response.StatusCode == 206 && response.Header.Get("Content-Range") == "") {
		http.Error(w, "unexpected range response", http.StatusBadGateway)
		return
	}
	for _, header := range []string{"Content-Length", "Content-Range"} {
		if value := response.Header.Get(header); value != "" {
			w.Header().Set(header, value)
		}
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.WriteHeader(response.StatusCode)
	_, _ = io.Copy(w, response.Body)
}
