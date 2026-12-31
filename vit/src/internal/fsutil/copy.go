package fsutil

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"

	"vit/internal/types"
)

// CopyFiles execute sequencelly all CopyFilesRequest passed.
// will report progress in the passed Copy Progress interface.
func CopyFiles(ctx context.Context, progress *CopyProgress, requests []types.CopyFilesRequest) (err error) {
	// TODO: is this really a panic case?
	if progress == nil {
		panic("BUG: CopyFiles received an empty progress!")
	}

	var totalItems int
	var totalBytes int64
	for _, req := range requests {
		for _, src := range req.Src {
			for _, stat := range src.Data {
				totalItems++
				totalBytes += stat.Size
			}
		}
	}
	isShown := totalItems > 0
	if isShown {
		progress.init("Copying", totalItems, totalBytes)
		defer func() { progress.close(err == nil) }()
	}

	for _, wave := range copyWaves(requests) {
		if err = ForEach(ctx, IOWorkers, wave, func(req types.CopyFilesRequest) error {
			return copyOneRequest(ctx, req, progress)
		}); err != nil {
			return err
		}
	}
	return nil
}

// CopyProgress is used to report progress using the passed types.ProgressWriter. Files are copied in
// parallel: each one reports its own bytes, one report at a time.
type CopyProgress struct {
	writer types.ProgressWriter
	mu     sync.Mutex
}

func NewCopyProgress(writer types.ProgressWriter) *CopyProgress {
	return &CopyProgress{writer: writer}
}

func (p *CopyProgress) init(operation string, totalItems int, totalBytes int64) {
	p.writer.InitProgress(types.ProgressManifest{
		Operation:  operation,
		TotalItems: totalItems,
		TotalBytes: totalBytes,
	})
}

func (p *CopyProgress) report(item types.ProgressItem) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.writer.UpdateProgress(item)
}

func (p *CopyProgress) close(success bool) {
	p.writer.CloseProgress(types.ProgressFinish{Status: success})
}

// -- FILE LOCAL -------------------------------------------------------------

func copyWaves(requests []types.CopyFilesRequest) [][]types.CopyFilesRequest {
	var waves [][]types.CopyFilesRequest
	waveOf := make([]int, len(requests))
	for i, req := range requests {
		w := 0
		for j := range i {
			if copiesOverlap(req, requests[j]) {
				w = max(w, waveOf[j]+1)
			}
		}
		waveOf[i] = w
		for len(waves) <= w {
			waves = append(waves, nil)
		}
		waves[w] = append(waves[w], req)
	}
	return waves
}

func copiesOverlap(a, b types.CopyFilesRequest) bool {
	return writesWhereOtherTouches(a, b) || writesWhereOtherTouches(b, a)
}

func writesWhereOtherTouches(writer, other types.CopyFilesRequest) bool {
	written := PathInternal(writer.DstRoot)
	if pathsNest(written, PathInternal(other.DstRoot)) {
		return true
	}
	for _, src := range other.Src {
		if pathsNest(written, PathInternal(src.RootAbsPath)) {
			return true
		}
	}
	return false
}

func pathsNest(a, b string) bool {
	return pathUnder(a, b) || pathUnder(b, a)
}

func pathUnder(p, root string) bool {
	return p == root || strings.HasPrefix(p, strings.TrimSuffix(root, "/")+"/")
}

func copyOneRequest(ctx context.Context, req types.CopyFilesRequest, progress *CopyProgress) error {
	dstRoot := PathOS(req.DstRoot)

	dstParent := DirOS(dstRoot)
	if err := os.MkdirAll(dstParent, 0o755); err != nil {
		return err
	}
	tmpDir, err := os.MkdirTemp(dstParent, ".copy-tmp-*")
	if err != nil {
		return fmt.Errorf("failed to create temp dir: %w", err)
	}
	cleanup := func() { os.RemoveAll(tmpDir) }

	var files []copiedFile
	dirs := map[string]bool{}
	for _, src := range req.Src {
		srcRoot := PathOS(src.RootAbsPath)
		for rel, stat := range src.Data {
			f := copiedFile{src: PathOS(srcRoot, rel), dst: PathOS(tmpDir, rel), size: stat.Size}
			files = append(files, f)
			dirs[DirOS(f.dst)] = true
		}
	}
	for _, src := range req.Link {
		srcRoot := PathOS(src.RootAbsPath)
		for rel, stat := range src.Data {
			f := copiedFile{src: PathOS(srcRoot, rel), dst: PathOS(tmpDir, rel), size: stat.Size, isLinked: true}
			files = append(files, f)
			dirs[DirOS(f.dst)] = true
		}
	}
	for dir := range dirs {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			cleanup()
			return err
		}
	}
	if err := ForEach(ctx, IOWorkers, files, func(f copiedFile) error {
		if f.isLinked {
			return linkReadOnly(f.src, f.dst, progress)
		}
		if err := copyFileDirect(ctx, f.src, f.dst, req.Writable, progress); err != nil {
			return err
		}
		if f.size == 0 {
			progress.report(types.ProgressItem{Name: BaseOS(f.src)}) // zero-byte files never report bytes
		}
		return nil
	}); err != nil {
		cleanup()
		return err
	}

	tmpInfo, err := os.Lstat(tmpDir)
	if err != nil {
		cleanup()
		return err
	}
	if err := syncDirOn(tmpDir, tmpInfo); err != nil {
		cleanup()
		return err
	}
	if err := renameKnown(tmpDir, dstRoot, tmpInfo); err != nil {
		cleanup()
		return err
	}

	_ = syncDirOn(dstParent, tmpInfo)
	return nil
}

type copiedFile struct {
	src, dst string
	size     int64
	isLinked bool
}

// linkReadOnly hard links src at dst and makes the file read-only, under both names.
func linkReadOnly(src, dst string, progress *CopyProgress) error {
	if err := os.Link(src, dst); err != nil {
		return err
	}
	if err := MakeFileReadOnly(dst); err != nil {
		return err
	}
	progress.report(types.ProgressItem{Name: BaseOS(src)})
	return nil
}

func copyFileDirect(ctx context.Context, src, dst string, writable bool, progress *CopyProgress) error {
	srcFile, err := os.Open(src)
	if err != nil {
		return err
	}
	defer srcFile.Close()

	srcInfo, err := srcFile.Stat()
	if err != nil {
		return err
	}

	mode := srcInfo.Mode()
	if writable {
		mode = 0o644 // seed a writable working copy from a read-only/sealed source
	}
	dstFile, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
	if err != nil {
		return err
	}
	defer dstFile.Close()

	reader := &progressReader{ctx: ctx, reader: srcFile, progress: progress,
		item: types.ProgressItem{Name: BaseOS(src), Size: srcInfo.Size()}}

	if _, err := io.Copy(dstFile, reader); err != nil {
		return err
	}
	return dstFile.Sync()
}

type progressReader struct {
	ctx      context.Context
	reader   io.Reader
	progress *CopyProgress
	item     types.ProgressItem
}

func (pr *progressReader) Read(p []byte) (int, error) {
	if err := pr.ctx.Err(); err != nil {
		return 0, err
	}
	n, err := pr.reader.Read(p)
	if n > 0 {
		pr.item.Done += int64(n)
		pr.progress.report(pr.item)
	}
	return n, err
}
