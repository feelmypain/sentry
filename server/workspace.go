package server

import (
	"bytes"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"
)

// Workspace file manager — browse / view / edit / download / upload / delete the
// shared work dir (s.m.dir), where all agents write their artifacts. Every path is
// confined to the work dir root (traversal via ".." is neutralised). All routes sit
// behind requireAuth (see Handler()).

const (
	maxWorkspaceRead   = 2 << 20   // 2 MiB: files bigger than this aren't inlined for view/edit (download instead)
	maxWorkspaceUpload = 512 << 20 // 512 MiB per upload request
)

// wsResolve maps a user-supplied relative path to an absolute path INSIDE the work
// dir. It returns ok=false if the path would escape the root. filepath.Clean on a
// rooted copy collapses any ".." so nothing can climb above the root.
// wsBase returns the workspace root the caller may see: the owner gets the whole
// data dir, every other account is confined to data/users/<name>. Non-owners with
// missing or invalid usernames receive "" (fail closed).
func (s *Server) wsBase(r *http.Request) string {
	if s == nil || s.m == nil || s.m.dir == "" {
		return ""
	}
	if isOwner(r) {
		return filepath.Clean(s.m.dir)
	}
	return s.userWorkDirForRole(usernameFrom(r), "user")
}

// userWorkDirForRole returns the on-disk workspace directory for username/role,
// creating isolated user directories as needed. Owners receive the data root;
// empty username with empty role (legacy unowned task) also receives the root;
// non-owners with missing or invalid usernames receive "" (fail closed).
func (s *Server) userWorkDirForRole(username, role string) string {
	dir := s.userWorkDirForRoleNoCreate(username, role)
	if dir != "" && role != "owner" && strings.TrimSpace(username) != "" {
		_ = os.MkdirAll(dir, 0o755)
	}
	return dir
}

// userWorkDirForRoleNoCreate computes the workspace path without creating it.
func (s *Server) userWorkDirForRoleNoCreate(username, role string) string {
	if s == nil || s.m == nil || s.m.dir == "" {
		return ""
	}
	root := filepath.Clean(s.m.dir)
	u := strings.TrimSpace(username)
	if role == "owner" || (role == "" && u == "") {
		return root
	}
	if !validUsername(u) {
		return ""
	}
	return filepath.Join(root, "users", strings.ToLower(u))
}

// userWorkDir resolves the workspace directory for an owning username (e.g. a
// task or conversation owner). Empty owner or owner-role accounts resolve to
// the root data dir; non-owner accounts resolve to data/users/<lower(owner)>.
func (s *Server) userWorkDir(owner string) string {
	if s == nil || s.m == nil || s.m.dir == "" {
		return ""
	}
	root := filepath.Clean(s.m.dir)
	u := strings.TrimSpace(owner)
	if u == "" {
		return root
	}
	if live, found, err := s.lookupUserLive(u); err == nil && found && live != nil {
		return s.userWorkDirForRole(live.Username, live.Role)
	}
	if u == "Sentry" {
		return root
	}
	return s.userWorkDirForRole(u, "user")
}

// userWorkRelPath returns the API-facing workspace path ("/" for owners,
// "users/<lower>" for standard accounts).
func (s *Server) userWorkRelPath(username, role string) string {
	u := strings.TrimSpace(username)
	if role == "owner" || (role == "" && u == "") {
		return "/"
	}
	if !validUsername(u) {
		return ""
	}
	return "users/" + strings.ToLower(u)
}

const maxWorkspaceWalkEntries = 50_000

// wsDirStats walks dir without following symlinks and returns regular file
// count and total byte size, capped at maxWorkspaceWalkEntries so large trees
// cannot stall admin listings.
func wsDirStats(dir string) (files int, totalBytes int64) {
	if dir == "" {
		return 0, 0
	}
	fi, err := os.Lstat(dir)
	if err != nil || !fi.IsDir() {
		return 0, 0
	}
	visited := 0
	_ = filepath.WalkDir(dir, func(_ string, d os.DirEntry, walkErr error) error {
		if visited >= maxWorkspaceWalkEntries {
			return filepath.SkipAll
		}
		visited++
		if walkErr != nil {
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		if d.IsDir() {
			return nil
		}
		if info, err := d.Info(); err == nil && info.Mode().IsRegular() {
			files++
			totalBytes += info.Size()
		}
		return nil
	})
	return files, totalBytes
}

// wsListEntries returns direct children of dir sorted directories-first then
// case-insensitively by name, capped at limit (<=0 means unlimited).
func wsListEntries(dir string, limit int) []wsEntry {
	out := []wsEntry{}
	if dir == "" {
		return out
	}
	ents, err := os.ReadDir(dir)
	if err != nil {
		return out
	}
	out = make([]wsEntry, 0, len(ents))
	for _, e := range ents {
		if e.Type()&os.ModeSymlink != 0 {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		out = append(out, wsEntry{
			Name:  e.Name(),
			Path:  e.Name(),
			Dir:   e.IsDir(),
			Size:  info.Size(),
			MTime: info.ModTime().UnixMilli(),
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Dir != out[j].Dir {
			return out[i].Dir
		}
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out
}

func isWithinDir(target, base string) bool {
	if target == base {
		return true
	}
	return strings.HasPrefix(target, base+string(os.PathSeparator))
}

// wsResolveInBase maps a user-supplied relative path to an absolute path INSIDE
// base, preserving symlink containment checks and fail-closed behavior.
func wsResolveInBase(base, rel string) (string, bool) {
	base = strings.TrimSpace(base)
	if base == "" {
		return "", false
	}
	base = filepath.Clean(base)
	realBase, err := filepath.EvalSymlinks(base)
	if err != nil {
		realBase = base
	}
	realBase = filepath.Clean(realBase)

	rel = strings.TrimPrefix(strings.TrimSpace(rel), "/")
	clean := filepath.Clean("/" + rel) // e.g. "/a/../../etc" → "/etc" (still rooted at "/")
	abs := filepath.Clean(filepath.Join(base, clean))
	if !isWithinDir(abs, base) {
		return "", false
	}

	// Verify symlink containment: walk up to the nearest existing component
	// (using Lstat so dangling symlinks are also caught) and ensure its resolved
	// target remains inside realBase.
	cur := abs
	for {
		_, lerr := os.Lstat(cur)
		if lerr == nil {
			resolved, serr := filepath.EvalSymlinks(cur)
			if serr != nil {
				return "", false
			}
			if !isWithinDir(filepath.Clean(resolved), realBase) {
				return "", false
			}
			break
		}
		if !os.IsNotExist(lerr) {
			return "", false
		}
		parent := filepath.Dir(cur)
		if parent == cur || !isWithinDir(parent, base) {
			break
		}
		cur = parent
	}
	return abs, true
}

// wsRelInBase renders an absolute path back as a base-relative path (forward slashes).
func wsRelInBase(base, abs string) string {
	base = strings.TrimSpace(base)
	if base == "" {
		return ""
	}
	base = filepath.Clean(base)
	rel, err := filepath.Rel(base, abs)
	if err != nil || rel == "." {
		return ""
	}
	return filepath.ToSlash(rel)
}

// workspaceDeniedPrefixes are platform-internal subtrees under the data root
// that the workspace file manager must not expose. traffic/_ca holds the
// capture proxy CA private key; traffic/_index holds the SQLite exchange index;
// traffic/_blobs holds captured bodies referenced by hash.
var workspaceDeniedPrefixes = []string{"traffic/_ca", "traffic/_index", "traffic/_blobs"}

// workspaceDeniedFilenames blocks direct access to capture CA key/cert or
// traffic SQLite database files even if relocated inside the data directory.
func workspacePathDenied(realRoot, realPath string) bool {
	rel, err := filepath.Rel(realRoot, realPath)
	if err != nil {
		return true // fail closed
	}
	rel = filepath.ToSlash(rel)
	if rel == ".." || strings.HasPrefix(rel, "../") || strings.HasPrefix(rel, "/") {
		return true // outside the root: fail closed
	}
	segs := strings.Split(rel, "/")
	for i, seg := range segs {
		segs[i] = strings.ToLower(strings.TrimRight(seg, ". "))
	}
	norm := strings.Join(segs, "/")
	for _, prefix := range workspaceDeniedPrefixes {
		if norm == prefix || strings.HasPrefix(norm, prefix+"/") {
			return true
		}
	}
	last := segs[len(segs)-1]
	if last == "ca.key" || last == "ca.crt" || last == "jwt.key" ||
		last == "traffic.db" || strings.HasPrefix(last, "traffic.db-") {
		return true
	}
	return false
}

// workspaceHoldsDenied reports whether a platform-internal subtree lies beneath
// path so removing path would remove it too.
func workspaceHoldsDenied(realRoot, path string) bool {
	rel, err := filepath.Rel(realRoot, path)
	if err != nil {
		return true // fail closed
	}
	segs := strings.Split(filepath.ToSlash(rel), "/")
	for i, seg := range segs {
		segs[i] = strings.ToLower(strings.TrimRight(seg, ". "))
	}
	norm := strings.Join(segs, "/")
	for _, prefix := range workspaceDeniedPrefixes {
		if norm == prefix || strings.HasPrefix(prefix, norm+"/") {
			return true
		}
	}
	return false
}

func (s *Server) wsDataRealRoot() string {
	if s == nil || s.m == nil || s.m.dir == "" {
		return ""
	}
	if rr, err := resolveRealRoot(s.m.dir); err == nil {
		return rr
	}
	return filepath.Clean(s.m.dir)
}

func (s *Server) wsResolve(r *http.Request, rel string) (string, bool) {
	abs, ok := wsResolveInBase(s.wsBase(r), rel)
	if !ok {
		return "", false
	}
	realRoot := s.wsDataRealRoot()
	if realRoot != "" {
		realTarget := abs
		if resolved, err := filepath.EvalSymlinks(abs); err == nil {
			realTarget = filepath.Clean(resolved)
		} else if parentResolved, perr := filepath.EvalSymlinks(filepath.Dir(abs)); perr == nil {
			realTarget = filepath.Clean(filepath.Join(parentResolved, filepath.Base(abs)))
		}
		if workspacePathDenied(realRoot, realTarget) {
			return "", false
		}
	}
	return abs, true
}

// wsRel renders an absolute path back as a workspace-relative path (forward slashes).
func (s *Server) wsRel(r *http.Request, abs string) string {
	return wsRelInBase(s.wsBase(r), abs)
}

type wsEntry struct {
	Name  string `json:"name"`
	Path  string `json:"path"`
	Dir   bool   `json:"dir"`
	Size  int64  `json:"size"`
	MTime int64  `json:"mtime"` // unix millis
}

// GET /api/workspace/list?path=<rel>
func (s *Server) wsList(w http.ResponseWriter, r *http.Request) {
	abs, ok := s.wsResolve(r, r.URL.Query().Get("path"))
	if !ok {
		writeErr(w, 400, "invalid path")
		return
	}
	fi, err := os.Stat(abs)
	if err != nil {
		writeErr(w, 404, "path does not exist")
		return
	}
	if !fi.IsDir() {
		writeErr(w, 400, "not a directory")
		return
	}
	ents, err := os.ReadDir(abs)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	out := make([]wsEntry, 0, len(ents))
	realRoot := s.wsDataRealRoot()
	for _, e := range ents {
		childAbs := filepath.Join(abs, e.Name())
		if realRoot != "" && workspacePathDenied(realRoot, childAbs) {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		out = append(out, wsEntry{
			Name:  e.Name(),
			Path:  s.wsRel(r, childAbs),
			Dir:   e.IsDir(),
			Size:  info.Size(),
			MTime: info.ModTime().UnixMilli(),
		})
	}
	// Directories first, each group sorted by name.
	sort.Slice(out, func(i, j int) bool {
		if out[i].Dir != out[j].Dir {
			return out[i].Dir
		}
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
	writeJSON(w, 200, map[string]any{"path": s.wsRel(r, abs), "entries": out})
}

// GET /api/workspace/read?path=<rel> — inline text for view/edit. Binary or oversize
// files return {binary:true}/{too_large:true} with no content (use download instead).
func (s *Server) wsRead(w http.ResponseWriter, r *http.Request) {
	abs, ok := s.wsResolve(r, r.URL.Query().Get("path"))
	if !ok {
		writeErr(w, 400, "invalid path")
		return
	}
	fi, err := os.Stat(abs)
	if err != nil {
		writeErr(w, 404, "file does not exist")
		return
	}
	if fi.IsDir() {
		writeErr(w, 400, "path is a directory and cannot be read as a file")
		return
	}
	if fi.Size() > maxWorkspaceRead {
		writeJSON(w, 200, map[string]any{"path": s.wsRel(r, abs), "size": fi.Size(), "too_large": true, "binary": true})
		return
	}
	data, err := os.ReadFile(abs)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if bytes.IndexByte(data, 0) >= 0 || !utf8.Valid(data) {
		writeJSON(w, 200, map[string]any{"path": s.wsRel(r, abs), "size": fi.Size(), "binary": true})
		return
	}
	writeJSON(w, 200, map[string]any{"path": s.wsRel(r, abs), "size": fi.Size(), "binary": false, "content": string(data)})
}

// POST /api/workspace/write  {path, content} — create/overwrite a text file.
func (s *Server) wsWrite(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Path    string `json:"path"`
		Content string `json:"content"`
	}
	if err := decode(r, &req); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	abs, ok := s.wsResolve(r, req.Path)
	if !ok || abs == s.wsBase(r) {
		writeErr(w, 400, "invalid path")
		return
	}
	if fi, err := os.Stat(abs); err == nil && fi.IsDir() {
		writeErr(w, 400, "target is a directory")
		return
	}
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if err := os.WriteFile(abs, []byte(req.Content), 0o644); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "path": s.wsRel(r, abs)})
}

// POST /api/workspace/mkdir  {path}
func (s *Server) wsMkdir(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Path string `json:"path"`
	}
	if err := decode(r, &req); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	abs, ok := s.wsResolve(r, req.Path)
	if !ok || abs == s.wsBase(r) {
		writeErr(w, 400, "invalid path")
		return
	}
	if err := os.MkdirAll(abs, 0o755); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "path": s.wsRel(r, abs)})
}

// DELETE /api/workspace/delete?path=<rel> — removes a file or a directory tree
// (confined to the work dir; the root itself can't be deleted).
func (s *Server) wsDelete(w http.ResponseWriter, r *http.Request) {
	abs, ok := s.wsResolve(r, r.URL.Query().Get("path"))
	if !ok {
		writeErr(w, 400, "invalid path")
		return
	}
	if abs == s.wsBase(r) {
		writeErr(w, 400, "cannot delete the workspace root directory")
		return
	}
	if realRoot := s.wsDataRealRoot(); realRoot != "" {
		realTarget := abs
		if resolved, err := filepath.EvalSymlinks(abs); err == nil {
			realTarget = filepath.Clean(resolved)
		}
		if workspaceHoldsDenied(realRoot, realTarget) {
			writeErr(w, 400, "cannot delete a directory that holds platform data (the capture CA, index, or blob store)")
			return
		}
	}
	if _, err := os.Stat(abs); err != nil {
		writeErr(w, 404, "path does not exist")
		return
	}
	if err := os.RemoveAll(abs); err != nil {
		writeErr(w, 500, safeFSErr(err))
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

// GET /api/workspace/download?path=<rel> — stream a file as an attachment.
func (s *Server) wsDownload(w http.ResponseWriter, r *http.Request) {
	abs, ok := s.wsResolve(r, r.URL.Query().Get("path"))
	if !ok {
		writeErr(w, 400, "invalid path")
		return
	}
	fi, err := os.Stat(abs)
	if err != nil || fi.IsDir() {
		writeErr(w, 404, "file does not exist")
		return
	}
	name := filepath.Base(abs)
	// RFC 5987 filename* keeps non-ASCII names intact; plain filename is the fallback.
	w.Header().Set("Content-Disposition", "attachment; filename=\""+sanitizeFilename(name)+"\"; filename*=UTF-8''"+url.PathEscape(name))
	http.ServeFile(w, r, abs)
}

// POST /api/workspace/upload?path=<dir> — multipart form field "file" (one or more).
func (s *Server) wsUpload(w http.ResponseWriter, r *http.Request) {
	dirAbs, ok := s.wsResolve(r, r.URL.Query().Get("path"))
	if !ok {
		writeErr(w, 400, "invalid path")
		return
	}
	if fi, err := os.Stat(dirAbs); err != nil || !fi.IsDir() {
		writeErr(w, 400, "target directory does not exist")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxWorkspaceUpload)
	if err := r.ParseMultipartForm(32 << 20); err != nil {
		writeErr(w, 400, "failed to parse upload or size limit exceeded: "+err.Error())
		return
	}
	files := r.MultipartForm.File["file"]
	if len(files) == 0 {
		writeErr(w, 400, "missing upload file (form field file)")
		return
	}
	saved := 0
	for _, hdr := range files {
		name := filepath.Base(hdr.Filename) // strip any path component
		if name == "" || name == "." || name == ".." {
			continue
		}
		destAbs, okd := s.wsResolve(r, filepath.Join(s.wsRel(r, dirAbs), name))
		if !okd {
			continue
		}
		if err := saveUpload(hdr, destAbs); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
		saved++
	}
	writeJSON(w, 200, map[string]any{"uploaded": saved})
}

func saveUpload(hdr *multipart.FileHeader, dest string) error {
	src, err := hdr.Open()
	if err != nil {
		return err
	}
	defer src.Close()
	out, err := os.Create(dest)
	if err != nil {
		return err
	}
	defer out.Close()
	_, err = io.Copy(out, src)
	return err
}

// sanitizeFilename strips characters unsafe for a Content-Disposition filename token.
func sanitizeFilename(name string) string {
	name = strings.ReplaceAll(name, "\"", "")
	name = strings.ReplaceAll(name, "\\", "")
	name = strings.ReplaceAll(name, "\n", "")
	name = strings.ReplaceAll(name, "\r", "")
	return name
}
