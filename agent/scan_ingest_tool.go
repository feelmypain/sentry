package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	acperm "github.com/Autumn-27/norma/permission"
	actool "github.com/Autumn-27/norma/tool"
	"github.com/feelmypain/sentry/db"
)

// scanMaxFileBytes caps the scanner output file size accepted by ingest_scan_output.
const scanMaxFileBytes = 32 << 20

var (
	errScanOutsideWorkDir = errors.New("outside the working directory")
	errScanNotRegular     = errors.New("not a regular file")
	errScanHardLinked     = errors.New("file has multiple hard links (nlink > 1), which is not allowed")
)

var scanReaders = map[string]func(io.Reader, *scanIngest) error{
	"nmap-xml": readNmapXML,
	"nuclei-jsonl": func(r io.Reader, s *scanIngest) (err error) {
		s.Oversized, err = readJSONLines(r, s.addNuclei)
		return err
	},
	"httpx-jsonl": func(r io.Reader, s *scanIngest) (err error) {
		s.Oversized, err = readJSONLines(r, s.addHttpx)
		return err
	},
	"ffuf-json": readFfufJSON,
}

type scanWorkRoot struct {
	*os.Root
	dir     string
	realDir string
}

func (w *scanWorkRoot) rel(p string) (string, error) {
	if strings.ContainsRune(p, 0) {
		return "", errScanOutsideWorkDir
	}
	if p == "" {
		return ".", nil
	}
	if filepath.IsAbs(p) {
		cleanP := filepath.Clean(p)
		r, err := filepath.Rel(w.dir, cleanP)
		if err != nil || !filepath.IsLocal(r) {
			if w.realDir != "" && w.realDir != w.dir {
				if rr, rerr := filepath.Rel(w.realDir, cleanP); rerr == nil && filepath.IsLocal(rr) {
					r, err = rr, nil
				}
			}
		}
		if err != nil {
			return "", errScanOutsideWorkDir
		}
		p = r
	}
	p = filepath.Clean(p)
	if !filepath.IsLocal(p) {
		return "", errScanOutsideWorkDir
	}
	return p, nil
}

// openScanWorkRoot opens dir strictly below base using component-by-component
// os.Root.OpenRoot so a symlinked run directory cannot redirect reads outside
// the workspace root.
func openScanWorkRoot(base, dir string) (*scanWorkRoot, error) {
	if strings.TrimSpace(dir) == "" {
		return nil, errors.New("no working directory for this run")
	}
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	absBase, err := filepath.Abs(base)
	if err != nil {
		return nil, err
	}
	rel, err := filepath.Rel(absBase, absDir)
	if err != nil || rel == "." || !filepath.IsLocal(rel) {
		return nil, errors.New("the working directory is not inside the workspace root")
	}
	realBase, err := filepath.EvalSymlinks(absBase)
	if err != nil {
		return nil, fmt.Errorf("workspace root: %w", err)
	}
	want := filepath.Join(realBase, rel)
	if got, err := filepath.EvalSymlinks(want); err != nil || got != want {
		return nil, errors.New("the working directory path contains a symlink")
	}
	r, err := os.OpenRoot(realBase)
	if err != nil {
		return nil, fmt.Errorf("workspace root: %w", err)
	}
	for _, c := range strings.Split(rel, string(filepath.Separator)) {
		next, err := r.OpenRoot(c)
		r.Close()
		if err != nil {
			return nil, fmt.Errorf("open working directory: %w", err)
		}
		r = next
	}
	return &scanWorkRoot{Root: r, dir: absDir, realDir: want}, nil
}

// openScanOutputFromRoot opens path strictly inside w, rejecting "..", any
// symlink component (external or internal, file or directory), non-regular
// files, hard-linked files (nlink > 1), and files exceeding scanMaxFileBytes.
func openScanOutputFromRoot(w *scanWorkRoot, path string) (*os.File, error) {
	if strings.TrimSpace(path) == "" {
		return nil, errors.New("path is required")
	}
	for _, el := range strings.FieldsFunc(path, func(r rune) bool { return r == '/' || r == '\\' }) {
		if el == ".." {
			return nil, errors.New("path must not contain ..")
		}
	}
	rel, err := w.rel(path)
	if err != nil {
		return nil, fmt.Errorf("%s is %w %s", path, err, w.dir)
	}
	if rel == "." {
		return nil, errScanNotRegular
	}
	parts := strings.Split(filepath.ToSlash(rel), "/")
	cur := ""
	for i, part := range parts {
		if i == 0 {
			cur = part
		} else {
			cur = filepath.Join(cur, part)
		}
		fi, err := w.Lstat(cur)
		if err != nil {
			return nil, err
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			return nil, errors.New("symlinks are not allowed")
		}
		if i == len(parts)-1 && !fi.Mode().IsRegular() {
			return nil, errScanNotRegular
		}
	}
	f, err := w.Open(rel)
	if err != nil {
		return nil, err
	}
	st, err := f.Stat()
	switch {
	case err != nil || !st.Mode().IsRegular():
		err = errScanNotRegular
	case extraHardLinks(st):
		err = errScanHardLinked
	case st.Size() > scanMaxFileBytes:
		err = fmt.Errorf("file is %d bytes, over the %d byte cap", st.Size(), scanMaxFileBytes)
	}
	if err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

// openScanOutput opens path confined inside root using os.OpenRoot.
func openScanOutput(root, path string) (*os.File, error) {
	if strings.TrimSpace(root) == "" {
		return nil, errors.New("no working directory for this run: the output file cannot be located")
	}
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return nil, fmt.Errorf("working directory: %w", err)
	}
	realRoot, err := filepath.EvalSymlinks(absRoot)
	if err != nil {
		return nil, fmt.Errorf("working directory: %w", err)
	}
	r, err := os.OpenRoot(realRoot)
	if err != nil {
		return nil, fmt.Errorf("working directory: %w", err)
	}
	defer r.Close()
	return openScanOutputFromRoot(&scanWorkRoot{Root: r, dir: absRoot, realDir: realRoot}, path)
}

func openScanOutputInBase(base, dir, path string) (*os.File, error) {
	if strings.TrimSpace(base) == "" {
		return openScanOutput(dir, path)
	}
	w, err := openScanWorkRoot(base, dir)
	if err != nil {
		return nil, err
	}
	defer w.Close()
	return openScanOutputFromRoot(w, path)
}

// ingestScanOutput parses a scanner output file deterministically and writes
// extracted assets (through insert_assets) and observed exploration facts
// without spending model context reading raw scan dumps.
func (t *ToolSet) ingestScanOutput() actool.CoreTool {
	const name = "ingest_scan_output"
	return actool.Build(actool.Spec{
		Name: name,
		Description: "Deterministically ingest a scanner output file without reading raw output into context. Write scanner output to a file with -oX (nmap), -jsonl -o (nuclei), -json -o (httpx), or -of json -o (ffuf), then call ingest_scan_output with the path (and optional format; omit or pass \"auto\" to auto-detect).\n" +
			"path must be inside your working directory; paths escaping it, symlinks, hard-linked files, and files over 32 MiB are refused. JSONL lines over 64 KiB and non-JSON lines are skipped and counted. One file yields at most 50000 assets and facts.\n" +
			"Extracted URLs have credentials stripped automatically. Target-controlled text (banners, titles, template names, extracted values) is stored only as a Go-quoted string in observed fact details. Re-ingesting the same file is idempotent.\n" +
			"Returns: {format, hosts, ports, urls, events, skipped, oversized_lines, over_cap, truncated, notable:{<type>:[at most 20]}, assets_written, asset_errors, facts_written, facts_existing, fact_errors}",
		Schema: obj(map[string]any{
			"path": str("path of the scanner output file, relative to your working directory"),
			"format": map[string]any{
				"type":        "string",
				"enum":        []string{"auto", "nmap-xml", "nuclei-jsonl", "httpx-jsonl", "ffuf-json"},
				"description": "scanner output format (optional; empty or \"auto\" auto-detects)",
			},
		}, "path"),
		Permissions: func(context.Context, json.RawMessage, acperm.Context) acperm.Decision { return acperm.Allowed() },
		Run: func(ctx context.Context, in json.RawMessage, tc *actool.ToolContext) (actool.Result, error) {
			return t.needExploration(name, func(ctx context.Context, in json.RawMessage) (actool.Result, error) {
				return t.runScanIngest(ctx, in, tc)
			})(ctx, in)
		},
	})
}

func (t *ToolSet) runScanIngest(ctx context.Context, in json.RawMessage, tc *actool.ToolContext) (actool.Result, error) {
	if t.as == nil {
		return actool.Errorf("ingest_scan_output is not enabled: AssetStore is not initialized"), nil
	}
	var a struct {
		Format string `json:"format"`
		Path   string `json:"path"`
	}
	if err := json.Unmarshal(in, &a); err != nil {
		return actool.Errorf("invalid input: " + err.Error()), nil
	}
	format, err := normalizeScanFormat(a.Format)
	if err != nil {
		return actool.Errorf(err.Error()), nil
	}
	root := ""
	if tc != nil {
		root = tc.WorkingDir
	}
	f, err := openScanOutputInBase(t.workBase, root, a.Path)
	if err != nil {
		return actool.Errorf(err.Error()), nil
	}
	defer f.Close()

	var reader io.Reader = io.LimitReader(f, scanMaxFileBytes)
	if format == "" {
		head := make([]byte, scanMaxLineBytes)
		n, readErr := io.ReadFull(reader, head)
		if readErr != nil && !errors.Is(readErr, io.EOF) && !errors.Is(readErr, io.ErrUnexpectedEOF) {
			return actool.Errorf("unable to read scanner output"), nil
		}
		head = head[:n]
		detected, detErr := detectScanFormat(head)
		if detErr != nil {
			return actool.Errorf("unable to detect scanner format; specify format explicitly (nmap-xml, nuclei-jsonl, httpx-jsonl, or ffuf-json)"), nil
		}
		format = detected
		reader = io.MultiReader(bytes.NewReader(head), reader)
	}

	read := scanReaders[format]
	if read == nil {
		return actool.Errorf("format must be auto, nmap-xml, nuclei-jsonl, httpx-jsonl, or ffuf-json"), nil
	}

	s := newScanIngest()
	if err := read(reader, s); err != nil {
		// Never reflect untrusted file contents via parser error text.
		return actool.Errorf("the file could not be parsed as " + format + " output"), nil
	}

	out := map[string]any{
		"format":          format,
		"hosts":           len(s.hosts),
		"ports":           s.Ports,
		"urls":            len(s.urls),
		"events":          s.Events,
		"skipped":         s.Skipped,
		"oversized_lines": s.Oversized,
		"over_cap":        s.OverCap,
		"truncated":       s.Truncated,
		"notable":         s.Notable,
	}
	if len(s.Assets) > 0 {
		raw, _ := json.Marshal(map[string]any{"assets": s.Assets})
		r, err := t.insertAssets().Call(ctx, raw, nil)
		if err != nil || r.IsError {
			return r, err
		}
		var res struct {
			Results []json.RawMessage `json:"results"`
			Errors  []struct {
				Error string `json:"error"`
			} `json:"errors"`
		}
		_ = json.Unmarshal([]byte(r.Flatten()), &res)
		out["assets_written"] = len(res.Results)
		if len(res.Errors) > 0 {
			var errs []string
			for _, e := range res.Errors[:min(len(res.Errors), scanNotableMax)] {
				errs = append(errs, e.Error)
			}
			out["asset_errors"] = map[string]any{"count": len(res.Errors), "first": errs}
		}
	}
	written, existing, errs, err := t.recordScanFacts(s.Facts)
	if err != nil {
		return actool.Errorf("facts: " + err.Error()), nil
	}
	out["facts_written"], out["facts_existing"] = written, existing
	if len(errs) > 0 {
		out["fact_errors"] = errs
	}
	return jsonResult(out)
}

// recordScanFacts writes observed facts not yet present in this exploration,
// deduplicating by (source, summary, detail).
func (t *ToolSet) recordScanFacts(facts []factItem) (written, existing int, errs []string, err error) {
	seen := map[string]bool{}
	key := func(source, summary, detail string) string { return source + "\x00" + summary + "\x00" + detail }
	for before, more := int64(0), true; more; {
		var nodes []*db.Node
		if nodes, more, err = t.ts.ListByKindPage(db.KindFact, before, 500); err != nil {
			return 0, 0, nil, err
		}
		for _, n := range nodes {
			var p struct {
				Summary string `json:"summary"`
				Detail  string `json:"detail"`
				Source  string `json:"source"`
			}
			if json.Unmarshal(n.Payload, &p) == nil {
				seen[key(p.Source, p.Summary, p.Detail)] = true
			}
			before = n.ID
		}
	}
	defaultIntent := int64(0)
	if t.ownerNode > 0 {
		if n, nerr := t.ts.GetNode(t.ownerNode); nerr == nil && n != nil && n.Kind == db.KindIntent {
			defaultIntent = t.ownerNode
		}
	}
	for _, f := range facts {
		k := key(f.Source, f.Summary, f.Detail)
		if seen[k] {
			existing++
			continue
		}
		if _, err := t.recordOneFact(f, defaultIntent); err != nil {
			if len(errs) < scanNotableMax {
				errs = append(errs, err.Error())
			}
			continue
		}
		seen[k] = true
		written++
	}
	return written, existing, errs, nil
}
