package server

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path"
	"strconv"
	"strings"

	"conduit/internal/engine"
	"conduit/internal/safefile"
	"conduit/internal/store"
)

// Bind mounts can give a directory unrelated names in different containers.
// Compare filesystem identities so scans never index database files, the
// worker credential, or the output tree and trigger a reprocessing loop.
func privatePaths(cfg Config) ([]os.FileInfo, error) {
	media, err := os.Stat(cfg.MediaDir)
	if err != nil {
		return nil, err
	}
	var excluded []os.FileInfo
	for _, name := range []string{cfg.ConfigDir, cfg.StagingDir, cfg.TokenFile, cfg.AdminProxyTokenFile} {
		if name == "" {
			continue
		}
		info, err := os.Stat(name)
		if err != nil {
			return nil, err
		}
		if os.SameFile(media, info) {
			return nil, errors.New("media must be separate from configuration and staging")
		}
		excluded = append(excluded, info)
	}
	return excluded, nil
}

func (s *Server) private(info os.FileInfo) bool {
	for _, excluded := range s.excluded {
		if os.SameFile(info, excluded) {
			return true
		}
	}
	return false
}

func (s *Server) addLibrary(name, dir string, extensions []string) (store.Library, error) {
	dir = strings.TrimSpace(dir)
	if dir == "/media" || dir == "/media/" {
		dir = "."
	} else {
		dir = strings.TrimPrefix(dir, "/media/")
	}
	dir = strings.TrimSuffix(dir, "/")
	if !fs.ValidPath(dir) || strings.ContainsAny(dir, "\\\x00") {
		return store.Library{}, fmt.Errorf("%w: choose a directory beneath /media", store.ErrInvalid)
	}
	// Resolve each component without accepting symlink aliases of other libraries.
	prefix := "."
	for _, part := range strings.Split(dir, "/") {
		prefix = path.Join(prefix, part)
		if info, err := s.media.Lstat(prefix); err != nil || !info.IsDir() || s.private(info) || strings.HasPrefix(part, ".conduit-") {
			return store.Library{}, fmt.Errorf("%w: %s is not an accessible media directory", store.ErrInvalid, dir)
		}
	}
	return s.db.AddLibrary(name, dir, extensions)
}

func (s *Server) startScan(id int64, confirmEmpty bool) error {
	if err := s.storageReady(); err != nil {
		return err
	}
	scan, err := s.db.BeginScan(id)
	if err != nil {
		return err
	}
	s.events.send()
	s.wg.Go(func() {
		s.indexMu.RLock()
		defer s.indexMu.RUnlock()
		err := s.walk(s.ctx, scan)
		if err == nil {
			err = s.storageReady()
		}
		if err == nil {
			if info, e := s.media.Lstat(scan.Path); e != nil || !info.IsDir() {
				err = errors.New("library directory disappeared during scan")
			}
		}
		if err == nil && !confirmEmpty {
			var empty bool
			empty, err = s.db.ScanWouldEmpty(scan)
			if empty && err == nil {
				err = errors.New("Library became empty; verify storage and confirm an empty scan")
			}
		}
		if err != nil {
			slog.Warn("scan interrupted", "library", scan.LibraryID, "error", err)
		}
		if err := s.db.FinishScan(scan, err); err != nil {
			slog.Error("finish scan", "error", err)
		}
		s.events.send()
	})
	return nil
}

func revision(info fs.FileInfo) string {
	return fmt.Sprintf("%d:%d", info.ModTime().UnixNano(), info.Size())
}

func fileRecord(pathname string, info fs.FileInfo) store.File {
	return store.File{Path: pathname, Size: info.Size(), Modified: info.ModTime().UnixMilli(), Revision: revision(info)}
}

func (s *Server) analyze(ctx context.Context, f *store.File, source *os.File, info fs.FileInfo) {
	f.Metadata = engine.Metadata{
		"file.name": path.Base(f.Path), "file.ext": strings.ToLower(path.Ext(f.Path)),
		"file.size": strconv.FormatInt(info.Size(), 10), "file.modified": strconv.FormatInt(info.ModTime().UnixMilli(), 10),
		"file.mtimeNs": strconv.FormatInt(info.ModTime().UnixNano(), 10),
	}
	engine.Analyze(ctx, safefile.Path(source), f.Metadata, s.analyzers...)
}

func (s *Server) walk(ctx context.Context, scan store.Scan) error {
	workflows, err := s.db.Workflows()
	if err != nil {
		return err
	}
	if info, err := s.media.Lstat(scan.Path); err != nil || !info.IsDir() {
		return errors.New("library directory unavailable")
	}
	allowed := make(map[string]struct{}, len(scan.Extensions))
	for _, ext := range scan.Extensions {
		allowed[ext] = struct{}{}
	}
	count := 0
	return fs.WalkDir(s.media.FS(), scan.Path, func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if strings.HasPrefix(d.Name(), ".conduit-") {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if !d.IsDir() && !d.Type().IsRegular() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if s.private(info) {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		ext := strings.ToLower(strings.TrimPrefix(path.Ext(d.Name()), "."))
		if _, ok := allowed[ext]; !ok {
			return nil
		}
		f := fileRecord(name, info)
		f.LibraryID = scan.LibraryID
		var source *os.File
		var opened fs.FileInfo
		cached, err := s.db.Cached(&f, func() (string, error) {
			var err error
			source, opened, err = safefile.OpenIn(s.media, name)
			if err != nil {
				return "", err
			}
			if !singleRegular(opened) || !os.SameFile(info, opened) || revision(opened) != f.Revision {
				return "", fmt.Errorf("%s changed while opening managed file", name)
			}
			hash, err := digestFile(ctx, source)
			if err != nil {
				return "", err
			}
			current, err := s.media.Lstat(name)
			if err != nil || !singleRegular(current) || !os.SameFile(opened, current) || revision(current) != f.Revision {
				return "", fmt.Errorf("%s changed during managed digest check", name)
			}
			return hash, nil
		})
		if source != nil {
			defer source.Close()
		}
		if err != nil {
			return err
		}
		// Refresh pre-graph video metadata once on rescan, without changing
		// the file revision or the metadata pinned by existing jobs.
		if !cached || (f.Metadata["media.videoCodec"] != "" && f.Metadata["media.dynamicRange"] == "") {
			if source == nil {
				source, opened, err = safefile.OpenIn(s.media, name)
				if err != nil {
					return err
				}
				defer source.Close()
				if !os.SameFile(info, opened) || revision(opened) != f.Revision {
					return fmt.Errorf("%s changed while opening", name)
				}
			}
			verified := f.Metadata["media.verifiedDigest"]
			mixes := f.Metadata["media.verifiedMixes"]
			s.analyze(ctx, &f, source, opened)
			if verified != "" {
				f.Metadata["media.verifiedDigest"] = verified
				if mixes != "" {
					f.Metadata["media.verifiedMixes"] = mixes
				}
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			if current, err := s.media.Lstat(name); err != nil || !os.SameFile(opened, current) || revision(current) != f.Revision {
				return fmt.Errorf("%s changed during analysis", name)
			}
		}
		if err := s.db.Index(scan, &f); err != nil {
			return err
		}
		if err := s.db.AutoQueueFiltered(f, workflows, func(plan engine.Plan) bool {
			if len(plan) != 1 || plan[0].Input != "source" || !plan[0].Publish {
				return false
			}
			if _, ok := s.registry[plan[0].Processor].(engine.Previewer); !ok {
				return false
			}
			item, err := s.project(ctx, f, plan, nil, store.AnalysisOverrides{})
			return err == nil && item.Category == "compliant"
		}); err != nil {
			return err
		}
		count++
		if count%25 == 0 {
			s.events.send()
		}
		return nil
	})
}
