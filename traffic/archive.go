package traffic

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
)

// maxIndexCompressed bounds the raw compressed blob read before decompression
// during archive FTS indexing.
const maxIndexCompressed = maxIndexBody * 4

// ArchiveSnapshot is the portable traffic subset embedded in one task archive.
// Large content-addressed bodies are copied alongside this manifest rather than
// base64-encoded, preserving deduplication and allowing the tar writer to stream.
type ArchiveSnapshot struct {
	Version   int               `json:"version"`
	Exchanges []ArchiveExchange `json:"exchanges"`
	Blobs     []string          `json:"blobs"`
}

type ArchiveExchange struct {
	ID          string `json:"id"`
	TS          int64  `json:"ts"`
	Host        string `json:"host"`
	Method      string `json:"method"`
	URLTemplate string `json:"url_template"`
	URL         string `json:"url"`
	Status      int    `json:"status"`
	ContentType string `json:"content_type"`
	ReqLen      int    `json:"req_len"`
	RespLen     int    `json:"resp_len"`
	ReqHead     string `json:"req_head"`
	ReqBody     []byte `json:"req_body,omitempty"`
	ReqBlob     string `json:"req_blob,omitempty"`
	RespHead    string `json:"resp_head"`
	RespBody    []byte `json:"resp_body,omitempty"`
	RespBlob    string `json:"resp_blob,omitempty"`
}

// ExportHosts writes an exact-host snapshot to dir. It holds the traffic writer
// lock while reading SQLite and blobs, so each body and its index row come from
// one consistent point in time.
func (t *Traffic) ExportHosts(hosts []string, dir string) (int64, error) {
	if t == nil || len(hosts) == 0 {
		return 0, nil
	}
	if err := os.MkdirAll(filepath.Join(dir, "blobs"), 0o700); err != nil {
		return 0, err
	}
	t.Flush()
	t.wmu.Lock()
	defer t.wmu.Unlock()
	unique := uniqueArchiveHosts(hosts)
	placeholders := make([]string, len(unique))
	args := make([]any, len(unique))
	for i, host := range unique {
		placeholders[i] = "?"
		args[i] = host
	}
	// Keep a single cursor even with a one-connection SQLite pool.
	rows, err := t.db.Query(`SELECT e.id,e.ts,e.host,e.method,e.url_template,e.url,e.status,e.content_type,e.req_len,e.resp_len,e.path,
  b.id IS NOT NULL, COALESCE(b.req_head,''), b.req_body, COALESCE(b.req_blob,''),
  COALESCE(b.resp_head,''), b.resp_body, COALESCE(b.resp_blob,'')
FROM exchanges e LEFT JOIN exchange_bodies b ON b.id=e.id
WHERE e.host IN (`+strings.Join(placeholders, ",")+`) ORDER BY e.ts,e.id`, args...)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	snapshot := ArchiveSnapshot{Version: 1}
	blobs := map[string]struct{}{}
	for rows.Next() {
		var item ArchiveExchange
		var legacyPath string
		var hasBody bool
		if err := rows.Scan(&item.ID, &item.TS, &item.Host, &item.Method, &item.URLTemplate,
			&item.URL, &item.Status, &item.ContentType, &item.ReqLen, &item.RespLen, &legacyPath,
			&hasBody, &item.ReqHead, &item.ReqBody, &item.ReqBlob,
			&item.RespHead, &item.RespBody, &item.RespBlob); err != nil {
			return 0, err
		}
		if !hasBody {
			if strings.TrimSpace(legacyPath) == "" {
				return 0, sql.ErrNoRows
			}
			if !filepath.IsLocal(legacyPath) {
				return 0, fmt.Errorf("invalid legacy traffic path %q", legacyPath)
			}
			req, readErr := readArchiveFile(filepath.Join(t.dir, legacyPath, "request.http"))
			if readErr != nil {
				return 0, readErr
			}
			resp, readErr := readArchiveFile(filepath.Join(t.dir, legacyPath, "response.http"))
			// Old captures without a response have no response body to preserve.
			if readErr != nil && !(os.IsNotExist(readErr) && item.RespLen == 0) {
				return 0, readErr
			}
			item.ReqHead, item.ReqBody = splitLegacyArchiveHTTP(req)
			item.RespHead, item.RespBody = splitLegacyArchiveHTTP(resp)
		}
		if err := normalizeArchiveExchange(&item); err != nil {
			return 0, err
		}
		for _, hash := range []string{item.ReqBlob, item.RespBlob} {
			if hash != "" {
				blobs[hash] = struct{}{}
			}
		}
		snapshot.Exchanges = append(snapshot.Exchanges, item)
	}
	if err := rows.Err(); err != nil {
		return 0, err
	}
	sizes := make(map[string]int64, len(blobs))
	blobDir := filepath.Join(dir, "blobs")
	for hash := range blobs {
		source, err := t.blobPath(hash)
		if err != nil {
			return 0, err
		}
		dstPath := filepath.Join(blobDir, hash+".bin")
		size, err := copyAndVerifyBlob(source, blobDir, dstPath, hash, 0o600)
		if err != nil {
			return 0, err
		}
		sizes[hash] = size
		snapshot.Blobs = append(snapshot.Blobs, hash)
	}
	if err := validateArchiveBodies(snapshot, func(hash string) (int64, error) {
		size, ok := sizes[hash]
		if !ok {
			return 0, fmt.Errorf("missing archived traffic blob %q", hash)
		}
		return size, nil
	}); err != nil {
		return 0, err
	}
	sort.Strings(snapshot.Blobs)
	if err := writeJSONAtomic(dir, filepath.Join(dir, "traffic.json"), snapshot, 0o600); err != nil {
		return 0, err
	}
	return int64(len(snapshot.Exchanges)), nil
}

// ImportArchive imports only missing exchange IDs. Current hot rows always win,
// and repeated restore attempts are safe after a partial external failure.
func (t *Traffic) ImportArchive(dir string) (int64, error) {
	if t == nil {
		return 0, nil
	}
	manifestPath := filepath.Join(dir, "traffic.json")
	mf, err := openArchiveRegular(manifestPath)
	if os.IsNotExist(err) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	var snapshot ArchiveSnapshot
	decErr := json.NewDecoder(mf).Decode(&snapshot)
	_ = mf.Close()
	if decErr != nil {
		return 0, decErr
	}
	if snapshot.Version != 1 {
		return 0, fmt.Errorf("unsupported traffic archive version %d", snapshot.Version)
	}
	t.Flush()
	t.wmu.Lock()
	defer t.wmu.Unlock()
	for i := range snapshot.Exchanges {
		if err := normalizeArchiveExchange(&snapshot.Exchanges[i]); err != nil {
			return 0, err
		}
	}
	// Validate and stage every blob in a single streaming read+hash pass before
	// changing any hot blob directory or metadata row.
	stageDir := ""
	if len(snapshot.Blobs) > 0 {
		stageDir, err = os.MkdirTemp(t.dir, ".restore-stage-*")
		if err != nil {
			return 0, err
		}
		defer func() { _ = os.RemoveAll(stageDir) }()
	}
	stagedBlobs := make(map[string]string, len(snapshot.Blobs))
	if err := validateArchiveBodies(snapshot, func(hash string) (int64, error) {
		stagedPath := filepath.Join(stageDir, hash+".bin")
		size, err := copyAndVerifyBlob(filepath.Join(dir, "blobs", hash+".bin"), stageDir, stagedPath, hash, 0o644)
		if err != nil {
			return 0, err
		}
		stagedBlobs[hash] = stagedPath
		return size, nil
	}); err != nil {
		return 0, err
	}
	dirtyBuckets := make(map[string]struct{}, len(snapshot.Blobs))
	for _, hash := range snapshot.Blobs {
		stagedPath, ok := stagedBlobs[hash]
		if !ok {
			continue
		}
		bucketDir, err := ensureBlobBucketDir(t.dir, hash)
		if err != nil {
			return 0, err
		}
		destination := filepath.Join(bucketDir, hash+".bin")
		if info, err := os.Lstat(destination); err == nil {
			if !info.Mode().IsRegular() {
				return 0, fmt.Errorf("traffic archive: blob destination %s is not a regular file", destination)
			}
			if _, verifyErr := verifyBlobFileStream(destination, hash); verifyErr == nil {
				continue
			}
		} else if !os.IsNotExist(err) {
			return 0, err
		}
		if err := os.Rename(stagedPath, destination); err != nil {
			return 0, err
		}
		t.invalidateVerifiedBlob(hash)
		delete(stagedBlobs, hash)
		dirtyBuckets[bucketDir] = struct{}{}
	}
	for bucketDir := range dirtyBuckets {
		if err := syncDir(bucketDir); err != nil {
			return 0, err
		}
	}
	tx, err := t.db.Begin()
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	insertEx, err := tx.Prepare(`INSERT OR IGNORE INTO exchanges(id,ts,host,method,url_template,url,status,content_type,req_len,resp_len,path)
VALUES(?,?,?,?,?,?,?,?,?,?,'')`)
	if err != nil {
		return 0, err
	}
	defer insertEx.Close()
	insertBody, err := tx.Prepare(`INSERT INTO exchange_bodies(id,req_head,req_body,req_blob,resp_head,resp_body,resp_blob)
VALUES(?,?,?,?,?,?,?)`)
	if err != nil {
		return 0, err
	}
	defer insertBody.Close()
	insertRef, err := tx.Prepare(`INSERT OR IGNORE INTO blob_refs(hash,exchange_id) VALUES(?,?)`)
	if err != nil {
		return 0, err
	}
	defer insertRef.Close()
	var (
		selectRowID *sql.Stmt
		insertFTS   *sql.Stmt
	)
	if t.fts {
		selectRowID, err = tx.Prepare(`SELECT rowid FROM exchanges WHERE id=?`)
		if err != nil {
			return 0, err
		}
		defer selectRowID.Close()
		insertFTS, err = tx.Prepare(`INSERT INTO ex_fts(rowid,content) VALUES(?,?)`)
		if err != nil {
			return 0, err
		}
		defer insertFTS.Close()
	}
	var imported int64
	for _, item := range snapshot.Exchanges {
		res, err := insertEx.Exec(item.ID, item.TS, item.Host, item.Method, item.URLTemplate,
			item.URL, item.Status, item.ContentType, item.ReqLen, item.RespLen)
		if err != nil {
			return imported, err
		}
		n, _ := res.RowsAffected()
		if n == 0 {
			continue
		}
		if _, err := insertBody.Exec(item.ID, item.ReqHead, item.ReqBody, nullIfEmpty(item.ReqBlob),
			item.RespHead, item.RespBody, nullIfEmpty(item.RespBlob)); err != nil {
			return imported, err
		}
		for _, hash := range []string{item.ReqBlob, item.RespBlob} {
			if hash != "" {
				if _, err := insertRef.Exec(hash, item.ID); err != nil {
					return imported, err
				}
			}
		}
		if t.fts {
			reqHeader, respHeader := archiveBodyHeaders(item)
			reqIndex, err := t.archiveIndex(storedBody{inline: item.ReqBody, hash: item.ReqBlob}, reqHeader)
			if err != nil {
				return imported, err
			}
			respIndex, err := t.archiveIndex(storedBody{inline: item.RespBody, hash: item.RespBlob}, respHeader)
			if err != nil {
				return imported, err
			}
			var rowID int64
			if err := selectRowID.QueryRow(item.ID).Scan(&rowID); err != nil {
				return imported, err
			}
			content := strings.Join([]string{item.URL, item.ReqHead, reqIndex, item.RespHead, respIndex}, "\n")
			if _, err := insertFTS.Exec(rowID, content); err != nil {
				return imported, err
			}
		}
		imported++
	}
	if err := tx.Commit(); err != nil {
		return imported, err
	}
	for _, item := range snapshot.Exchanges {
		t.advanceIDFloorLocked(item.ID)
	}
	return imported, nil
}

// splitLegacyArchiveHTTP splits a legacy .http capture on its first blank line.
func splitLegacyArchiveHTTP(raw []byte) (string, []byte) {
	for start := 0; start < len(raw); {
		relEnd := bytes.IndexByte(raw[start:], '\n')
		if relEnd < 0 {
			break
		}
		end := start + relEnd + 1
		line := raw[start:end]
		if bytes.Equal(line, []byte("\n")) || bytes.Equal(line, []byte("\r\n")) {
			return string(raw[:start]), raw[end:]
		}
		start = end
	}
	return string(raw), nil
}

func archiveBodyHeaders(item ArchiveExchange) (http.Header, http.Header) {
	request := parseHTTPHeaderBlock(item.ReqHead)
	response := parseHTTPHeaderBlock(item.RespHead)
	if response.Get("Content-Type") == "" && item.ContentType != "" {
		response.Set("Content-Type", item.ContentType)
	}
	return request, response
}

func (t *Traffic) archiveIndex(body storedBody, header http.Header) (string, error) {
	raw := body.inline
	if body.hash != "" {
		hash := strings.ToLower(strings.TrimSpace(body.hash))
		if !blobHashRe.MatchString(hash) {
			return string(body.inline), nil
		}
		path, err := t.blobPath(hash)
		if err != nil {
			return string(body.inline), nil
		}
		f, err := openArchiveRegular(path)
		if err != nil {
			return "", err
		}
		defer f.Close()
		limit := int64(maxIndexBody)
		if archiveIndexDecodes(header) {
			limit = int64(maxIndexCompressed)
		}
		raw, err = io.ReadAll(io.LimitReader(f, limit+1))
		if err != nil {
			return "", err
		}
		if archiveIndexDecodes(header) && int64(len(raw)) > limit {
			return string(body.inline), nil
		}
	}
	text := ""
	if !isBinaryBody(header.Get("Content-Type"), raw) {
		text = string(clipBytes(raw, maxIndexBody))
	}
	if decoded, ok := indexBody(header, raw); ok {
		text = decoded
	}
	return text, nil
}

func archiveIndexDecodes(header http.Header) bool {
	if isBinaryBody(header.Get("Content-Type"), nil) {
		return false
	}
	enc := strings.ToLower(strings.TrimSpace(header.Get("Content-Encoding")))
	if strings.Contains(enc, ",") {
		return false
	}
	switch enc {
	case "gzip", "x-gzip", "deflate", "br":
		return true
	default:
		return false
	}
}

func uniqueArchiveHosts(hosts []string) []string {
	seen := make(map[string]struct{}, len(hosts))
	out := make([]string, 0, len(hosts))
	for _, host := range hosts {
		// Preserve exact host casing because SQLite host=? comparisons are
		// case-sensitive during archive export and crash recovery.
		host = strings.TrimSpace(host)
		if host == "" {
			continue
		}
		if _, exists := seen[host]; exists {
			continue
		}
		seen[host] = struct{}{}
		out = append(out, host)
	}
	sort.Strings(out)
	return out
}

var legacyArchiveBlobRe = regexp.MustCompile(`^@blob sha256:([0-9a-f]{64}) \(len=([0-9]+)\)$`)

// Earlier traffic archives placed the entire legacy .http file in the head
// field. Separate its body, including the old content-addressed placeholder,
// before checking lengths or restoring it to exchange_bodies.
func normalizeArchiveExchange(item *ArchiveExchange) error {
	for _, side := range []struct {
		name   string
		head   *string
		body   *[]byte
		blob   *string
		length int
	}{
		{"request", &item.ReqHead, &item.ReqBody, &item.ReqBlob, item.ReqLen},
		{"response", &item.RespHead, &item.RespBody, &item.RespBlob, item.RespLen},
	} {
		if side.length < 0 {
			return fmt.Errorf("traffic %s %s has negative body length", item.ID, side.name)
		}
		if *side.blob == "" && len(*side.body) == 0 {
			raw := []byte(*side.head)
			separator, headEnd := bytes.Index(raw, []byte("\n\n")), 1
			if crlf := bytes.Index(raw, []byte("\r\n\r\n")); crlf >= 0 && (separator < 0 || crlf < separator) {
				separator, headEnd = crlf, 2
			}
			if separator < 0 {
				continue
			}
			*side.head = string(raw[:separator+headEnd])
			*side.body = raw[separator+2*headEnd:]
		}
		if *side.blob == "" {
			if marker := legacyArchiveBlobRe.FindSubmatch(*side.body); marker != nil && len(*side.body) != side.length {
				length, err := strconv.Atoi(string(marker[2]))
				if err != nil || length != side.length {
					return fmt.Errorf("traffic %s %s legacy blob length mismatch", item.ID, side.name)
				}
				*side.blob = string(marker[1])
				*side.body = nil
			}
		}
	}
	return nil
}

func validateArchiveBodies(snapshot ArchiveSnapshot, blobSize func(string) (int64, error)) error {
	sizes := make(map[string]int64, len(snapshot.Blobs))
	for _, hash := range snapshot.Blobs {
		if !blobHashRe.MatchString(hash) {
			return fmt.Errorf("invalid archived traffic blob %q", hash)
		}
		if _, checked := sizes[hash]; checked {
			continue
		}
		size, err := blobSize(hash)
		if err != nil {
			return err
		}
		sizes[hash] = size
	}
	for _, item := range snapshot.Exchanges {
		for _, side := range []struct {
			name   string
			body   []byte
			blob   string
			length int
		}{
			{"request", item.ReqBody, item.ReqBlob, item.ReqLen},
			{"response", item.RespBody, item.RespBlob, item.RespLen},
		} {
			size := int64(len(side.body))
			if side.blob != "" {
				var present bool
				size, present = sizes[side.blob]
				if !present {
					return fmt.Errorf("traffic %s %s references unlisted blob %q", item.ID, side.name, side.blob)
				}
			}
			if size != int64(side.length) {
				return fmt.Errorf("traffic %s %s body length mismatch: got %d, want %d", item.ID, side.name, size, side.length)
			}
		}
	}
	return nil
}

func openArchiveRegular(path string) (*os.File, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("traffic archive file is not regular: %s", path)
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	st, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	if !st.Mode().IsRegular() || !os.SameFile(info, st) {
		_ = f.Close()
		return nil, fmt.Errorf("traffic archive file is not regular: %s", path)
	}
	return f, nil
}

func verifyBlobFileStream(path, hash string) (int64, error) {
	f, err := openArchiveRegular(path)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return 0, err
	}
	if hex.EncodeToString(h.Sum(nil)) != hash {
		return 0, fmt.Errorf("traffic blob checksum mismatch: %s", hash)
	}
	return n, nil
}

func copyAndVerifyBlob(srcPath, dstDir, dstPath, hash string, mode os.FileMode) (int64, error) {
	src, err := openArchiveRegular(srcPath)
	if err != nil {
		return 0, err
	}
	defer src.Close()
	tmp, err := os.CreateTemp(dstDir, ".blob-*.tmp")
	if err != nil {
		return 0, err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = tmp.Close()
			_ = os.Remove(tmpName)
		}
	}()
	if err := tmp.Chmod(mode); err != nil {
		return 0, err
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(tmp, h), src)
	if err != nil {
		return 0, err
	}
	if hex.EncodeToString(h.Sum(nil)) != hash {
		return 0, fmt.Errorf("traffic blob checksum mismatch: %s", hash)
	}
	syncErr := tmp.Sync()
	closeErr := tmp.Close()
	cleanup = false
	if err := errors.Join(syncErr, closeErr); err != nil {
		_ = os.Remove(tmpName)
		return 0, err
	}
	if err := os.Rename(tmpName, dstPath); err != nil {
		_ = os.Remove(tmpName)
		return 0, err
	}
	return n, nil
}

func writeFileAtomic(dir, dstPath string, data []byte, mode os.FileMode) error {
	tmp, err := os.CreateTemp(dir, ".write-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = tmp.Close()
			_ = os.Remove(tmpName)
		}
	}()
	if err := tmp.Chmod(mode); err != nil {
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		return err
	}
	syncErr := tmp.Sync()
	closeErr := tmp.Close()
	cleanup = false
	if err := errors.Join(syncErr, closeErr); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, dstPath); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return syncDir(dir)
}

func writeJSONAtomic(dir, dstPath string, v any, mode os.FileMode) error {
	tmp, err := os.CreateTemp(dir, ".manifest-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = tmp.Close()
			_ = os.Remove(tmpName)
		}
	}()
	if err := tmp.Chmod(mode); err != nil {
		return err
	}
	if err := json.NewEncoder(tmp).Encode(v); err != nil {
		return err
	}
	syncErr := tmp.Sync()
	closeErr := tmp.Close()
	cleanup = false
	if err := errors.Join(syncErr, closeErr); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, dstPath); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return syncDir(dir)
}

func syncDir(path string) error {
	d, err := os.Open(path)
	if err != nil {
		return err
	}
	info, statErr := d.Stat()
	if statErr != nil {
		_ = d.Close()
		return statErr
	}
	if !info.IsDir() {
		_ = d.Close()
		return fmt.Errorf("traffic sync path is not a directory: %s", path)
	}
	if runtime.GOOS == "windows" {
		return d.Close()
	}
	return errors.Join(d.Sync(), d.Close())
}

func readArchiveFile(path string) ([]byte, error) {
	f, err := openArchiveRegular(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(f)
}

func ensureBlobBucketDir(root, hash string) (string, error) {
	dir := root
	for _, component := range []string{"_blobs", "sha256", hash[:2]} {
		dir = filepath.Join(dir, component)
		if err := os.Mkdir(dir, 0o700); err != nil && !os.IsExist(err) {
			return "", err
		}
		info, err := os.Lstat(dir)
		if err != nil {
			return "", err
		}
		if !info.IsDir() {
			return "", fmt.Errorf("traffic blob directory is not a directory: %s", dir)
		}
	}
	return dir, nil
}

// A complete, synced temporary file is renamed into the managed store. Both
// capture and archive operations hold wmu, so no row can observe half a body.
func installArchiveBlob(root, destination string, data []byte, hash string) error {
	dir, err := ensureBlobBucketDir(root, hash)
	if err != nil {
		return err
	}
	if current, err := readArchiveFile(destination); err == nil {
		if bytes.Equal(current, data) {
			return nil
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	f, err := os.CreateTemp(dir, ".restore-*.tmp")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(f.Name()) }()
	defer func() { _ = f.Close() }()
	if err := f.Chmod(0o644); err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(f.Name(), destination); err != nil {
		return err
	}
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}
