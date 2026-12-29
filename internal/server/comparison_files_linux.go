package server

import (
	"context"
	"io/fs"
	"mime"
	"net/http"
	"os"
	"path"
	"strings"
	"syscall"
	"time"

	"conduit/internal/store"
	"golang.org/x/sys/unix"
)

type comparisonPin struct {
	uploadIdentity
	changed syscall.Timespec
}

type comparisonPins struct {
	source, result comparisonPin
}

type comparisonFiles struct {
	source, result *os.File
	pins           comparisonPins
}

func (f comparisonFiles) close() {
	f.source.Close()
	f.result.Close()
}

// Walk pinned directories one component at a time, so private-root exclusions
// are checked on the very same directories used to open the next component.
func (s *Server) comparisonFile(root *os.Root, name, rev string, size int64) (*os.File, comparisonPin, error) {
	if !fs.ValidPath(name) || name == "." {
		return nil, comparisonPin{}, store.ErrConflict
	}
	dir, err := root.Open(".")
	if err != nil {
		return nil, comparisonPin{}, err
	}
	defer func() { dir.Close() }()
	for {
		part, rest, more := strings.Cut(name, "/")
		if strings.HasPrefix(part, ".conduit-") {
			return nil, comparisonPin{}, store.ErrConflict
		}
		if !more {
			break
		}
		fd, err := unix.Openat2(int(dir.Fd()), part, &unix.OpenHow{
			Flags:   unix.O_PATH | unix.O_DIRECTORY | unix.O_CLOEXEC,
			Resolve: unix.RESOLVE_BENEATH | unix.RESOLVE_NO_SYMLINKS | unix.RESOLVE_NO_XDEV,
		})
		if err != nil {
			return nil, comparisonPin{}, err
		}
		dir.Close()
		dir = os.NewFile(uintptr(fd), part)
		if info, err := dir.Stat(); err != nil || s.private(info) {
			return nil, comparisonPin{}, store.ErrConflict
		}
		name = rest
	}
	f, err := changeOpen(dir, name)
	if err != nil {
		return nil, comparisonPin{}, err
	}
	info, err := f.Stat()
	if err != nil || !singleRegular(info) || s.private(info) || info.Size() != size || (rev != "" && revision(info) != rev) {
		f.Close()
		return nil, comparisonPin{}, store.ErrConflict
	}
	return f, comparisonPin{fileIdentity(info), info.Sys().(*syscall.Stat_t).Ctim}, nil
}

func (s *Server) openComparison(ctx context.Context, snap comparisonSnapshot) (comparisonFiles, error) {
	var files comparisonFiles
	if !s.mediaHealth.Check(ctx).Healthy || !s.stageHealth.Check(ctx).Healthy {
		return files, store.ErrConflict
	}
	var err error
	files.source, files.pins.source, err = s.comparisonFile(s.media, snap.path, snap.revision, snap.sourceSize)
	if err != nil {
		return comparisonFiles{}, err
	}
	files.result, files.pins.result, err = s.comparisonFile(s.stage, snap.result, "", snap.resultSize)
	if err != nil {
		files.source.Close()
		return comparisonFiles{}, err
	}
	return files, nil
}

// ServeContent removes Cache-Control on range errors. Even these responses
// are private and should never be cached by the authenticating proxy.
type comparisonWriter struct{ http.ResponseWriter }

func (w comparisonWriter) WriteHeader(status int) {
	w.Header().Set("Cache-Control", "no-store")
	w.ResponseWriter.WriteHeader(status)
}

func (s *Server) serveComparison(w http.ResponseWriter, r *http.Request, side string) {
	w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
	if site := r.Header.Get("Sec-Fetch-Site"); site != "" && site != "none" && site != "same-origin" {
		problem(w, store.ErrSession)
		return
	}
	id, err := resourceID(r)
	if err != nil || (r.URL.RawQuery != "" && r.URL.RawQuery != "download=1") {
		problem(w, store.ErrInvalid)
		return
	}
	pair, files, err := s.resolveComparison(r.Context(), id, r.PathValue("handle"), false)
	if err != nil {
		problem(w, err)
		return
	}
	defer files.close()
	f, name := files.source, pair.snapshot.path
	if side == "result" {
		f, name = files.result, pair.snapshot.result
	}
	// Never let a filename or content sniffing select an active document type.
	ext := strings.ToLower(path.Ext(name))
	format := mime.TypeByExtension(ext)
	if ext == ".mkv" {
		format = "video/x-matroska"
	} else if ext == ".mp4" || ext == ".m4v" {
		format = "video/mp4"
	} else if !strings.HasPrefix(format, "video/") {
		format, ext = "application/octet-stream", ".bin"
	}
	w.Header().Set("Content-Type", format)
	if r.URL.RawQuery == "download=1" {
		w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": side + ext}))
	}
	http.ServeContent(comparisonWriter{w}, r, side+ext, time.Time{}, f)
}
