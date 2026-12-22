package lex

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// checkCodexFileWritable probes an existing file without changing its bytes.
// Refresh uses it before its first write so a later permission error cannot
// leave already-written fragments or manifests out of sync.
func checkCodexFileWritable(path string) error {
	if specialFile(path) {
		return fmt.Errorf("%s: %w", path, errSpecialFragment)
	}
	file, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("%s: check write permission: %w", path, err)
	}
	if err := file.Close(); err != nil {
		return fmt.Errorf("%s: check write permission: %w", path, err)
	}
	return nil
}

// checkCodexDirWritable checks that files can be added to or removed from dir;
// a missing dir will be created inside its nearest existing parent.
func checkCodexDirWritable(dir string) error {
	const writeAndSearch = 0o3
	err := syscall.Access(dir, writeAndSearch)
	if errors.Is(err, fs.ErrNotExist) && filepath.Dir(dir) != dir {
		return checkCodexDirWritable(filepath.Dir(dir))
	}
	if err != nil {
		return fmt.Errorf("%s: check write permission: %w", dir, err)
	}
	return nil
}

// checkCodexWrite prevents writes through aliases of protected codex files.
func checkCodexWrite(codex, target string, allowed ...string) error {
	guard, err := newCodexWriteGuard(codex)
	if err != nil {
		return err
	}
	return guard.check(target, allowed...)
}

// codexWriteGuard is a per-command snapshot of protected inodes.
type codexWriteGuard struct {
	files []protectedPath
	dirs  []protectedPath
}

func newCodexWriteGuard(codex string) (*codexWriteGuard, error) {
	files, dirs, err := codexProtectedPaths(codex)
	if err != nil {
		return nil, err
	}
	return &codexWriteGuard{files: files, dirs: dirs}, nil
}

func (g *codexWriteGuard) check(target string, allowed ...string) error {
	allowedTargets, err := allowedWriteTargets(allowed)
	if err != nil {
		return err
	}
	info, err := os.Stat(target)
	if err == nil {
		return g.checkExistingTarget(target, info, allowedTargets)
	}
	if !os.IsNotExist(err) {
		return fmt.Errorf("%s: inspect write target: %w", target, err)
	}
	if li, lerr := os.Lstat(target); lerr == nil && li.Mode()&os.ModeSymlink != 0 {
		return g.checkDanglingTarget(target, allowed...)
	}
	return g.checkMissingTarget(target, allowedTargets)
}

func allowedWriteTargets(paths []string) ([]allowedWriteTarget, error) {
	var targets []allowedWriteTarget
	for _, path := range paths {
		if _, err := os.Stat(path); err != nil && !os.IsNotExist(err) {
			return nil, fmt.Errorf("%s: inspect allowed write target: %w", path, err)
		}
		parent, err := existingParentInfo(path)
		if err != nil {
			return nil, fmt.Errorf("%s: inspect allowed write directory: %w", path, err)
		}
		if parent != nil {
			targets = append(targets, allowedWriteTarget{parent: parent, name: filepath.Base(path)})
		}
	}
	return targets, nil
}

func (g *codexWriteGuard) checkExistingTarget(target string, info os.FileInfo, allowed []allowedWriteTarget) error {
	parent, err := existingParentInfo(target)
	if err != nil {
		return fmt.Errorf("%s: inspect write directory: %w", target, err)
	}
	for _, item := range g.files {
		if !os.SameFile(info, item.info) {
			continue
		}
		if parent != nil && isAllowedProtectedEntry(parent, filepath.Base(target), item.path, allowed) {
			continue
		}
		return fmt.Errorf("%s: refusing to write through an alias of %s", target, item.path)
	}
	return nil
}

func (g *codexWriteGuard) checkDanglingTarget(target string, allowed ...string) error {
	link, err := os.Readlink(target)
	if err != nil {
		return fmt.Errorf("%s: inspect dangling symlink: %w", target, err)
	}
	destination := link
	if !filepath.IsAbs(destination) {
		destination = parentForWrite(target) + string(filepath.Separator) + destination
	}
	return g.check(destination, allowed...)
}

func (g *codexWriteGuard) checkMissingTarget(target string, allowed []allowedWriteTarget) error {
	parent := parentForWrite(target)
	parentInfo, err := os.Stat(parent)
	for os.IsNotExist(err) && parent != parentForWrite(parent) {
		parent = parentForWrite(parent)
		parentInfo, err = os.Stat(parent)
	}
	if err != nil {
		return fmt.Errorf("%s: inspect write directory: %w", target, err)
	}
	if isAllowedMissingTarget(parentInfo, filepath.Base(target), allowed) {
		return nil
	}
	for _, item := range g.dirs {
		if os.SameFile(parentInfo, item.info) {
			return fmt.Errorf("%s: refusing to write inside protected directory %s", target, item.path)
		}
	}
	return nil
}

func isAllowedProtectedEntry(parent os.FileInfo, name, protectedPath string, allowed []allowedWriteTarget) bool {
	if !isAllowedMissingTarget(parent, name, allowed) || filepath.Base(protectedPath) != name {
		return false
	}
	protectedParent, err := os.Stat(filepath.Dir(protectedPath))
	return err == nil && os.SameFile(parent, protectedParent)
}

func existingParentInfo(path string) (os.FileInfo, error) {
	parent := parentForWrite(path)
	for {
		info, err := os.Stat(parent)
		if err == nil {
			return info, nil
		}
		if !os.IsNotExist(err) {
			return nil, err
		}
		next := parentForWrite(parent)
		if next == parent {
			return nil, nil
		}
		parent = next
	}
}

type allowedWriteTarget struct {
	parent os.FileInfo
	name   string
}

func isAllowedMissingTarget(parent os.FileInfo, name string, allowed []allowedWriteTarget) bool {
	for _, item := range allowed {
		if name == item.name && os.SameFile(parent, item.parent) {
			return true
		}
	}
	return false
}

// parentForWrite preserves dot-dot and symlink components for the kernel to resolve.
func parentForWrite(target string) string {
	sep := strings.LastIndexByte(target, filepath.Separator)
	if sep < 0 {
		return "."
	}
	if sep == 0 {
		return string(filepath.Separator)
	}
	return target[:sep]
}

func writeCodexFile(codex, target string, data []byte, allowed ...string) error {
	guard, err := newCodexWriteGuard(codex)
	if err != nil {
		return err
	}
	return writeCodexFileWithGuard(guard, codex, target, data, allowed...)
}

func writeCodexFileWithGuard(guard *codexWriteGuard, codex, target string, data []byte, allowed ...string) error {
	if guard == nil {
		var err error
		guard, err = newCodexWriteGuard(codex)
		if err != nil {
			return err
		}
	}
	if err := guard.check(target, allowed...); err != nil {
		return err
	}
	return os.WriteFile(target, data, fileMode)
}

type protectedPath struct {
	path string
	info os.FileInfo
}

func codexProtectedPaths(codex string) ([]protectedPath, []protectedPath, error) {
	files, dirs, err := protectedFragmentPaths(filepath.Join(codex, "frag"))
	if err != nil {
		return nil, nil, err
	}
	manifests, manifestDirs, err := protectedManifestPaths(codex)
	if err != nil {
		return nil, nil, err
	}
	return append(files, manifests...), append(dirs, manifestDirs...), nil
}

func protectedFragmentPaths(fragRoot string) ([]protectedPath, []protectedPath, error) {
	var files, dirs []protectedPath
	if resolved, err := filepath.EvalSymlinks(fragRoot); err == nil {
		fragRoot = resolved
	} else if !os.IsNotExist(err) {
		return nil, nil, fmt.Errorf("%s: inspect fragment directory: %w", fragRoot, err)
	}
	if _, err := os.Stat(fragRoot); os.IsNotExist(err) {
		return files, dirs, nil
	} else if err != nil {
		return nil, nil, fmt.Errorf("%s: inspect fragment directory: %w", fragRoot, err)
	}
	err := filepath.WalkDir(fragRoot, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		info, err := os.Stat(path)
		if os.IsNotExist(err) || errors.Is(err, syscall.ENOTDIR) {
			return nil
		}
		if err != nil {
			return err
		}
		if info.IsDir() {
			dirs = append(dirs, protectedPath{path: path, info: info})
		} else if filepath.Ext(path) == ".md" {
			files = append(files, protectedPath{path: path, info: info})
		}
		return nil
	})
	if err != nil {
		return nil, nil, fmt.Errorf("%s: inspect fragments: %w", fragRoot, err)
	}
	return files, dirs, nil
}

func protectedManifestPaths(codex string) ([]protectedPath, []protectedPath, error) {
	manifestRoot := filepath.Join(codex, "manifest")
	paths, err := filepath.Glob(filepath.Join(manifestRoot, "*.yaml"))
	if err != nil {
		return nil, nil, fmt.Errorf("%s: list manifests: %w", manifestRoot, err)
	}
	var files, dirs []protectedPath
	if info, err := os.Stat(manifestRoot); err == nil {
		dirs = append(dirs, protectedPath{path: manifestRoot, info: info})
	} else if !os.IsNotExist(err) {
		return nil, nil, fmt.Errorf("%s: inspect manifest directory: %w", manifestRoot, err)
	}
	for _, path := range paths {
		manifestFiles, err := protectedManifestFiles(codex, path)
		if err != nil {
			return nil, nil, err
		}
		files = append(files, manifestFiles...)
	}
	return files, dirs, nil
}

func protectedManifestFiles(codex, path string) ([]protectedPath, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("%s: inspect manifest: %w", path, err)
	}
	files := []protectedPath{{path: path, info: info}}
	m, err := readManifest(path)
	if err != nil {
		return nil, fmt.Errorf("%s: read manifest: %w", path, err)
	}
	for _, id := range m.parts {
		fragment := filepath.Join(codex, "frag", filepath.FromSlash(id)+".md")
		info, err := os.Stat(fragment)
		if os.IsNotExist(err) || errors.Is(err, syscall.ENOTDIR) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("%s: inspect fragment: %w", fragment, err)
		}
		files = append(files, protectedPath{path: fragment, info: info})
	}
	return files, nil
}
