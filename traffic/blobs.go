package traffic

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"
)

var (
	sanitizeReplacer = strings.NewReplacer("/", "_", "\\", "_", ":", "_", "?", "_", "*", "_", "\"", "_", "<", "_", ">", "_", "|", "_")
	blobHashRe       = regexp.MustCompile(`^[0-9a-f]{64}$`)
	legacyBlobRefRe  = regexp.MustCompile(`@blob sha256:([0-9a-f]{64})`)
)

// storedBody is one body after the inline/spill decision: inline is what goes in
// the SQLite column (the whole body, or a preview when spilled), hash names the
// blob when it spilled, and index is the text handed to FTS (empty for binary).
type storedBody struct {
	inline []byte
	hash   string
	index  string
}

func (t *Traffic) acquireInflightBlob(h string) {
	if h == "" {
		return
	}
	t.inflightMu.Lock()
	if t.inflightBlobs == nil {
		t.inflightBlobs = make(map[string]int)
	}
	t.inflightBlobs[h]++
	if t.gcActive > 0 {
		if t.gcRecentBlobs == nil {
			t.gcRecentBlobs = make(map[string]struct{})
		}
		t.gcRecentBlobs[h] = struct{}{}
	}
	t.inflightMu.Unlock()
}

func (t *Traffic) releaseInflightBlob(h string) {
	if h == "" {
		return
	}
	t.inflightMu.Lock()
	if n := t.inflightBlobs[h]; n <= 1 {
		delete(t.inflightBlobs, h)
	} else {
		t.inflightBlobs[h] = n - 1
	}
	t.inflightMu.Unlock()
}

// spill decides where one body lives. Small bodies stay inline. Large ones are
// written to the content-addressed store and keep a readable preview inline so a
// reader can identify them without fetching the blob. Either way, text bodies
// are handed to the full-text index in full (up to maxIndexBody) — indexing is
// independent of where the bytes end up.
//
// When a body spills, spill acquires an in-flight reference on the returned hash;
// callers MUST pair a non-empty storedBody.hash with releaseInflightBlob once
// the blob reference is committed to SQLite (or abandoned).
func (t *Traffic) spill(body []byte, contentType string) storedBody {
	if len(body) == 0 {
		return storedBody{}
	}
	text := !isBinaryBody(contentType, body)
	indexText := func() string {
		if !text {
			return ""
		}
		return string(clipBytes(body, maxIndexBody))
	}
	if len(body) <= maxInlineBody {
		return storedBody{inline: body, index: indexText()}
	}

	sum := sha256.Sum256(body)
	h := hex.EncodeToString(sum[:])
	t.acquireInflightBlob(h)
	// One bucket level (256 buckets) is enough to keep any single directory small;
	// the store only ever holds bodies above maxInlineBody, deduplicated by hash.
	blobDir := filepath.Join(t.dir, "_blobs", "sha256", h[:2])
	blobPath := filepath.Join(blobDir, h+".bin")
	if err := writeBlobAtomic(blobDir, blobPath, h, body); err != nil {
		t.releaseInflightBlob(h)
		log.Printf("[traffic] failed to write blob %s: %v", h, err)
		return storedBody{inline: clipBytes(body, blobPreview), index: indexText()}
	}
	sb := storedBody{hash: h, index: indexText()}
	if text {
		sb.inline = []byte(truncateUTF8(body, blobPreview))
	} else {
		sb.inline = []byte(binaryTag(contentType, body))
	}
	return sb
}

// writeBlobAtomic ensures blobPath exists with body without racing concurrent
// spill() writers or bucket directory cleanup in gcBlobs().
func writeBlobAtomic(blobDir, blobPath, h string, body []byte) error {
	if _, err := os.Stat(blobPath); err == nil {
		return nil
	} else if !os.IsNotExist(err) {
		return err
	}
	var tmp *os.File
	var err error
	for attempt := 0; attempt < 3; attempt++ {
		if err = os.MkdirAll(blobDir, 0o755); err != nil {
			return err
		}
		tmp, err = os.CreateTemp(blobDir, h+".*.tmp")
		if err == nil {
			break
		}
		if !os.IsNotExist(err) {
			return err
		}
	}
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := tmp.Write(body); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o644); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, blobPath); err != nil {
		if _, statErr := os.Stat(blobPath); statErr == nil {
			return nil
		}
		return err
	}
	cleanup = false
	return nil
}

// binaryTypes are content-type prefixes whose bodies are never worth indexing or
// previewing as text. Anything not listed is treated as text (with a NUL-byte
// check as backstop), so unusual-but-searchable types like application/sql or a
// bare text/* are not silently dropped from the index.
var binaryTypes = []string{
	"image/", "audio/", "video/", "font/",
	"application/octet-stream", "application/zip", "application/gzip",
	"application/x-gzip", "application/x-tar", "application/x-7z-compressed",
	"application/x-rar", "application/pdf", "application/x-msdownload",
	"application/vnd.android.package-archive", "application/java-archive",
	"application/wasm", "application/x-shockwave-flash",
}

func isBinaryBody(contentType string, body []byte) bool {
	ct := strings.ToLower(strings.TrimSpace(contentType))
	if i := strings.IndexByte(ct, ';'); i >= 0 {
		ct = strings.TrimSpace(ct[:i])
	}
	for _, p := range binaryTypes {
		if strings.HasPrefix(ct, p) {
			return true
		}
	}
	// Backstop for mislabeled or absent content types: real text does not carry
	// NUL bytes, so a NUL in the head of the body means binary regardless.
	return bytes.IndexByte(clipBytes(body, 512), 0) >= 0
}

// binaryTag describes a spilled binary body in one line, including the leading
// magic bytes so a reader can recognize the format without downloading it.
func binaryTag(contentType string, body []byte) string {
	ct := strings.TrimSpace(contentType)
	if ct == "" {
		ct = "application/octet-stream"
	}
	magic := hex.EncodeToString(clipBytes(body, 4))
	return fmt.Sprintf("[binary %s, %d bytes, magic=%s]", ct, len(body), magic)
}

func clipBytes(b []byte, n int) []byte {
	if len(b) <= n {
		return b
	}
	return b[:n]
}

// truncateUTF8 cuts b to at most n bytes without splitting a multi-byte rune,
// so a preview never ends in half a CJK character.
func truncateUTF8(b []byte, n int) string {
	if len(b) <= n {
		return string(b)
	}
	b = b[:n]
	// A rune is at most 4 bytes, so backing off 3 bytes always finds the boundary
	// (unless the input was already invalid UTF-8, in which case we keep the cut).
	for i := 0; i < utf8.UTFMax-1 && len(b) > 0; i++ {
		if r, size := utf8.DecodeLastRune(b); r != utf8.RuneError || size != 1 {
			break
		}
		b = b[:len(b)-1]
	}
	return string(b)
}

func sanitize(s string) string {
	out := sanitizeReplacer.Replace(s)
	if out == "" || out == "_" {
		return "root"
	}
	if len(out) > 120 {
		out = out[:120]
	}
	return out
}

// blobPath locates a stored blob. Current writes use one bucket level; blobs
// written before that change used two, so both layouts are probed rather than
// migrated.
func (t *Traffic) blobPath(hash string) (string, error) {
	hash = strings.ToLower(strings.TrimSpace(hash))
	// Validated as pure hex before touching the filesystem, so a crafted hash can
	// never traverse out of the blob directory.
	if !blobHashRe.MatchString(hash) {
		return "", fmt.Errorf("invalid blob hash")
	}
	for _, p := range []string{
		filepath.Join(t.dir, "_blobs", "sha256", hash[:2], hash+".bin"),
		filepath.Join(t.dir, "_blobs", "sha256", hash[:2], hash[2:4], hash+".bin"),
	} {
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p, nil
		}
	}
	return "", fmt.Errorf("blob %s does not exist", hash)
}

// Blob opens a spilled body for streaming; the caller must close the file.
// Streaming matters here: the driver exposes no incremental BLOB API, so keeping
// large bodies on disk is what lets them be served without loading them whole.
func (t *Traffic) Blob(hash string) (*os.File, int64, error) {
	p, err := t.blobPath(hash)
	if err != nil {
		return nil, 0, err
	}
	f, err := os.Open(p)
	if err != nil {
		return nil, 0, err
	}
	st, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, 0, err
	}
	return f, st.Size(), nil
}

// BlobRange reads at most length bytes of a blob from offset, and reports the
// blob's total size. Used by the agent tool to page through a large body without
// pulling all of it into the model's context.
func (t *Traffic) BlobRange(hash string, offset, length int64) (data []byte, total int64, err error) {
	f, size, err := t.Blob(hash)
	if err != nil {
		return nil, 0, err
	}
	defer f.Close()
	offset, length, empty := clampBlobRange(offset, length, size)
	if empty {
		return nil, size, nil
	}
	buf := make([]byte, length)
	n, err := f.ReadAt(buf, offset)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, size, err
	}
	return buf[:n], size, nil
}

// clampBlobRange returns a safe (offset, length) for a blob of size bytes.
// length > size-offset is used instead of offset+length > size so a huge
// length cannot wrap int64 and skip the cap.
func clampBlobRange(offset, length, size int64) (off, n int64, empty bool) {
	if offset < 0 {
		offset = 0
	}
	if size <= 0 || offset >= size {
		return offset, 0, true
	}
	remain := size - offset
	if length <= 0 || length > remain {
		length = remain
	}
	return offset, length, false
}

// gcBlobs removes blobs that no remaining exchange references. Live references
// are snapshotted under wmu (together with inflightBlobs), then wmu is released
// before walking the filesystem and unlinking unreferenced blobs. Emptied bucket
// directories are removed as well. Callers MUST NOT hold wmu.
func (t *Traffic) gcBlobs() error {
	t.wmu.Lock()
	if t.stopping() {
		t.wmu.Unlock()
		return nil
	}
	refs, hasLegacy, err := t.liveBlobRefsLocked()
	if err != nil {
		t.wmu.Unlock()
		return err
	}
	t.inflightMu.Lock()
	for h := range t.inflightBlobs {
		refs[h] = struct{}{}
	}
	t.gcActive++
	t.inflightMu.Unlock()
	t.wmu.Unlock()

	defer func() {
		t.inflightMu.Lock()
		t.gcActive--
		if t.gcActive == 0 {
			clear(t.gcRecentBlobs)
		}
		t.inflightMu.Unlock()
	}()

	if hasLegacy {
		if err := t.legacyBlobRefs(refs); err != nil {
			return err
		}
	}

	root := filepath.Join(t.dir, "_blobs", "sha256")
	var buckets []string
	if err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d == nil {
			return nil
		}
		if d.IsDir() {
			if p != root {
				buckets = append(buckets, p)
			}
			return nil
		}
		if !strings.HasSuffix(d.Name(), ".bin") {
			return nil
		}
		h := strings.TrimSuffix(d.Name(), ".bin")
		if _, ok := refs[h]; ok {
			return nil
		}
		t.inflightMu.Lock()
		_, recent := t.gcRecentBlobs[h]
		if t.inflightBlobs[h] == 0 && !recent {
			_ = os.Remove(p)
		}
		t.inflightMu.Unlock()
		return nil
	}); err != nil {
		return err
	}
	// Deepest first, so a two-level bucket left by the old layout collapses fully.
	// Remove fails harmlessly on a non-empty directory — exactly the guard needed
	// to avoid deleting a bucket that still holds live blobs.
	sort.Slice(buckets, func(i, j int) bool { return len(buckets[i]) > len(buckets[j]) })
	for _, b := range buckets {
		_ = os.Remove(b)
	}
	return nil
}

// liveBlobRefsLocked reads committed blob references from SQLite and reports
// whether any pre-SQLite legacy rows exist. Callers must hold wmu.
func (t *Traffic) liveBlobRefsLocked() (refs map[string]struct{}, hasLegacy bool, err error) {
	refs = make(map[string]struct{})
	rows, err := t.db.Query(`SELECT DISTINCT hash FROM blob_refs`)
	if err != nil {
		return nil, false, err
	}
	for rows.Next() {
		var h string
		if err := rows.Scan(&h); err != nil {
			rows.Close()
			return nil, false, err
		}
		refs[h] = struct{}{}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, false, err
	}
	var legacyCount int
	if err := t.db.QueryRow(`SELECT COUNT(*) FROM exchanges WHERE path<>''`).Scan(&legacyCount); err != nil {
		return nil, false, err
	}
	return refs, legacyCount > 0, nil
}

// legacyBlobRefs adds hashes referenced by pre-SQLite exchanges, whose bodies are
// still .http files on disk holding "@blob sha256:<hex>" pointers. Without this
// the first collection after the upgrade would delete blobs that history still
// points at. Skipped entirely once no legacy rows remain — the steady state — so
// the tree walk is transitional rather than a permanent cost.
func (t *Traffic) legacyBlobRefs(refs map[string]struct{}) error {
	return filepath.WalkDir(t.dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d == nil {
			return nil // skip unreadable entries
		}
		if d.IsDir() {
			// _blobs/_index/_ca never contain references; skip their subtrees.
			if p != t.dir && strings.HasPrefix(d.Name(), "_") {
				return filepath.SkipDir
			}
			return nil
		}
		if nm := d.Name(); nm != "request.http" && nm != "response.http" {
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return nil
		}
		for _, m := range legacyBlobRefRe.FindAllSubmatch(b, -1) {
			refs[string(m[1])] = struct{}{}
		}
		return nil
	})
}
