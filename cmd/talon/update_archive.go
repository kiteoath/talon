package main

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
)

// stageUpdatePackage verifies and extracts a release package into stagingDir.
// The installation itself is not touched: the caller only starts the detached
// updater after this function succeeds.
//
// Windows zip packages are strict: every regular file (except SHA256SUMS
// itself) must appear in SHA256SUMS with a matching digest. Linux tarballs
// verify every listed digest but tolerate an older SHA256SUMS that lists only
// the binary. A package without SHA256SUMS is accepted after a successful
// extraction and a required-binary check, as specified for the upgrade path.
func stageUpdatePackage(pkgPath, stagingDir string) error {
	if err := os.RemoveAll(stagingDir); err != nil {
		return fmt.Errorf("清理 staging 失败：%v", err)
	}
	if err := os.MkdirAll(stagingDir, 0o755); err != nil {
		return fmt.Errorf("创建 staging 失败：%v", err)
	}

	f, err := os.Open(pkgPath)
	if err != nil {
		return err
	}
	var magic [4]byte
	_, readErr := io.ReadFull(f, magic[:])
	_ = f.Close()
	if readErr != nil {
		return fmt.Errorf("安装包太短：%v", readErr)
	}

	strict := false
	switch {
	case magic[0] == 'P' && magic[1] == 'K':
		strict = true
		if err := extractZipPackage(pkgPath, stagingDir); err != nil {
			return err
		}
	case magic[0] == 0x1f && magic[1] == 0x8b:
		if err := extractTarGzPackage(pkgPath, stagingDir); err != nil {
			return err
		}
	default:
		return fmt.Errorf("无法识别的安装包格式（既不是 zip 也不是 tar.gz）")
	}

	required := "talon"
	if runtime.GOOS == "windows" {
		required = "talon.exe"
	}
	st, err := os.Stat(filepath.Join(stagingDir, required))
	if err != nil || st.IsDir() || st.Size() == 0 {
		return fmt.Errorf("安装包里没有可用的 %s", required)
	}
	if _, err := os.Stat(filepath.Join(stagingDir, "SHA256SUMS")); os.IsNotExist(err) {
		// No manifest: the requirement is to at least reject an implausibly
		// small binary, then trust a successful extraction.
		const minimum = 1 << 20
		if st.Size() < minimum {
			return fmt.Errorf("安装包没有 SHA256SUMS，且 %s 只有 %d 字节（小于 %d），拒绝升级",
				required, st.Size(), minimum)
		}
	}

	if err := verifyStagedChecksums(stagingDir, strict); err != nil {
		return err
	}
	return nil
}

func normalizeArchiveName(name string) (string, error) {
	name = strings.ReplaceAll(strings.TrimSpace(name), "\\", "/")
	for strings.HasPrefix(name, "./") {
		name = strings.TrimPrefix(name, "./")
	}
	name = strings.TrimPrefix(name, "/")
	name = path.Clean(name)
	if name == "" || name == "." {
		return "", nil
	}
	if name == ".." || strings.HasPrefix(name, "../") || path.IsAbs(name) {
		return "", fmt.Errorf("安装包含有不安全路径 %q", name)
	}
	return name, nil
}

func commonTopDir(names []string) string {
	top := ""
	for _, name := range names {
		name = strings.TrimSuffix(name, "/")
		if name == "" {
			continue
		}
		first, _, ok := strings.Cut(name, "/")
		if !ok {
			// A file at the archive root means there is no single wrapper
			// directory to strip.
			return ""
		}
		if top == "" {
			top = first
		} else if top != first {
			return ""
		}
	}
	return top
}

func stripTopDir(name, top string) string {
	if top == "" {
		return name
	}
	if name == top {
		return ""
	}
	if strings.HasPrefix(name, top+"/") {
		return strings.TrimPrefix(name, top+"/")
	}
	return name
}

func safeJoinStaging(stagingDir, rel string) (string, error) {
	rel = path.Clean(strings.TrimPrefix(rel, "/"))
	if rel == "." || rel == "" {
		return stagingDir, nil
	}
	dest := filepath.Join(stagingDir, filepath.FromSlash(rel))
	prefix := filepath.Clean(stagingDir) + string(os.PathSeparator)
	if dest != filepath.Clean(stagingDir) && !strings.HasPrefix(dest, prefix) {
		return "", fmt.Errorf("安装包含有不安全路径 %q", rel)
	}
	return dest, nil
}

func extractZipPackage(pkgPath, stagingDir string) error {
	r, err := zip.OpenReader(pkgPath)
	if err != nil {
		return fmt.Errorf("打开 zip 失败：%v", err)
	}
	defer r.Close()

	names := make([]string, 0, len(r.File))
	for _, zf := range r.File {
		name, err := normalizeArchiveName(zf.Name)
		if err != nil {
			return err
		}
		if name == "" || strings.HasPrefix(name, "__MACOSX/") || zf.FileInfo().IsDir() {
			continue
		}
		names = append(names, name)
	}
	top := commonTopDir(names)

	for _, zf := range r.File {
		name, err := normalizeArchiveName(zf.Name)
		if err != nil {
			return err
		}
		if name == "" || strings.HasPrefix(name, "__MACOSX/") {
			continue
		}
		name = stripTopDir(name, top)
		if name == "" {
			continue
		}
		info := zf.FileInfo()
		if info.IsDir() {
			dest, err := safeJoinStaging(stagingDir, name)
			if err != nil {
				return err
			}
			if err := os.MkdirAll(dest, 0o755); err != nil {
				return err
			}
			continue
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("安装包内不允许符号链接：%s", zf.Name)
		}
		dest, err := safeJoinStaging(stagingDir, name)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
			return err
		}
		in, err := zf.Open()
		if err != nil {
			return fmt.Errorf("读取 %s 失败：%v", zf.Name, err)
		}
		mode := sanitizeMode(name, info.Mode())
		err = writeStagedFile(dest, in, mode)
		_ = in.Close()
		if err != nil {
			return err
		}
	}
	return nil
}

type tarInfo struct {
	name     string
	typeflag byte
	linkname string
	mode     os.FileMode
}

func scanTarGz(pkgPath string) ([]tarInfo, string, error) {
	f, err := os.Open(pkgPath)
	if err != nil {
		return nil, "", err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return nil, "", fmt.Errorf("打开 tar.gz 失败：%v", err)
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	var infos []tarInfo
	var names []string
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, "", fmt.Errorf("读取 tar 失败：%v", err)
		}
		name, err := normalizeArchiveName(hdr.Name)
		if err != nil {
			return nil, "", err
		}
		if name == "" {
			continue
		}
		infos = append(infos, tarInfo{
			name:     name,
			typeflag: hdr.Typeflag,
			linkname: hdr.Linkname,
			mode:     os.FileMode(hdr.Mode),
		})
		if hdr.Typeflag != tar.TypeDir {
			names = append(names, name)
		}
	}
	return infos, commonTopDir(names), nil
}

func extractTarGzPackage(pkgPath, stagingDir string) error {
	infos, top, err := scanTarGz(pkgPath)
	if err != nil {
		return err
	}
	for _, info := range infos {
		info.name = stripTopDir(info.name, top)
		if info.name == "" {
			continue
		}
		switch info.typeflag {
		case tar.TypeDir:
			dest, err := safeJoinStaging(stagingDir, info.name)
			if err != nil {
				return err
			}
			if err := os.MkdirAll(dest, 0o755); err != nil {
				return err
			}
		case tar.TypeSymlink:
			return fmt.Errorf("安装包内不允许符号链接：%s", info.name)
		}
	}

	f, err := os.Open(pkgPath)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return fmt.Errorf("打开 tar.gz 失败：%v", err)
	}
	defer gz.Close()
	tr := tar.NewReader(gz)

	type hardLink struct {
		dest   string
		target string
	}
	var links []hardLink
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return fmt.Errorf("读取 tar 失败：%v", err)
		}
		name, err := normalizeArchiveName(hdr.Name)
		if err != nil {
			return err
		}
		name = stripTopDir(name, top)
		if name == "" {
			continue
		}
		switch hdr.Typeflag {
		case tar.TypeDir:
			continue
		case tar.TypeReg, tar.TypeRegA:
			dest, err := safeJoinStaging(stagingDir, name)
			if err != nil {
				return err
			}
			if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
				return err
			}
			mode := sanitizeMode(name, os.FileMode(hdr.Mode))
			if err := writeStagedFile(dest, tr, mode); err != nil {
				return err
			}
		case tar.TypeLink:
			target, err := normalizeArchiveName(hdr.Linkname)
			if err != nil {
				return err
			}
			target = stripTopDir(target, top)
			dest, err := safeJoinStaging(stagingDir, name)
			if err != nil {
				return err
			}
			links = append(links, hardLink{dest: dest, target: target})
		case tar.TypeSymlink:
			return fmt.Errorf("安装包内不允许符号链接：%s", name)
		}
	}

	// tar lists entries in lexical order, so a hard link can precede its
	// target. Resolve links only after all regular files exist.
	for _, link := range links {
		target, err := safeJoinStaging(stagingDir, link.target)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(link.dest), 0o755); err != nil {
			return err
		}
		_ = os.Remove(link.dest)
		if err := os.Link(target, link.dest); err != nil {
			if err := copyFile(target, link.dest, 0o755); err != nil {
				return fmt.Errorf("创建硬链接 %s -> %s 失败：%v", link.dest, target, err)
			}
		}
	}
	return nil
}

func sanitizeMode(name string, mode os.FileMode) os.FileMode {
	perm := mode.Perm()
	if perm == 0 {
		perm = 0o644
	}
	base := filepath.Base(name)
	if base == "talon" || base == "talon.exe" || strings.HasSuffix(base, ".sh") ||
		strings.HasPrefix(base, "talon-linux-") {
		perm |= 0o111
	}
	return perm
}

func writeStagedFile(dest string, src io.Reader, mode os.FileMode) error {
	out, err := os.OpenFile(dest, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, mode)
	if err != nil {
		return fmt.Errorf("创建 %s 失败：%v", dest, err)
	}
	_, copyErr := io.Copy(out, src)
	syncErr := out.Sync()
	closeErr := out.Close()
	if copyErr != nil {
		return fmt.Errorf("写入 %s 失败：%v", dest, copyErr)
	}
	if syncErr != nil {
		return fmt.Errorf("同步 %s 失败：%v", dest, syncErr)
	}
	if closeErr != nil {
		return fmt.Errorf("关闭 %s 失败：%v", dest, closeErr)
	}
	_ = os.Chmod(dest, mode)
	return nil
}

type checksumEntry struct {
	hash string
	name string
}

func parseSHA256SUMS(data string) ([]checksumEntry, error) {
	var out []checksumEntry
	for lineNo, line := range strings.Split(data, "\n") {
		line = strings.TrimRight(line, "\r")
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		idx := strings.IndexAny(line, " \t")
		if idx <= 0 {
			return nil, fmt.Errorf("SHA256SUMS 第 %d 行格式非法", lineNo+1)
		}
		hash := strings.ToLower(strings.TrimSpace(line[:idx]))
		if len(hash) != 64 {
			return nil, fmt.Errorf("SHA256SUMS 第 %d 行不是 sha256", lineNo+1)
		}
		if _, err := hex.DecodeString(hash); err != nil {
			return nil, fmt.Errorf("SHA256SUMS 第 %d 行不是 sha256", lineNo+1)
		}
		name := strings.TrimSpace(line[idx:])
		name = strings.TrimPrefix(name, "*")
		name = strings.TrimSpace(name)
		name = strings.TrimPrefix(name, "./")
		if name == "" {
			return nil, fmt.Errorf("SHA256SUMS 第 %d 行没有文件名", lineNo+1)
		}
		out = append(out, checksumEntry{hash: hash, name: name})
	}
	return out, nil
}

func sha256File(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func verifyStagedChecksums(stagingDir string, strict bool) error {
	sumsPath := filepath.Join(stagingDir, "SHA256SUMS")
	data, err := os.ReadFile(sumsPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("读取 SHA256SUMS 失败：%v", err)
	}
	entries, err := parseSHA256SUMS(string(data))
	if err != nil {
		return err
	}
	listed := make(map[string]bool, len(entries))
	for _, entry := range entries {
		rel := path.Clean(strings.ReplaceAll(entry.name, "\\", "/"))
		rel = strings.TrimPrefix(rel, "./")
		if rel == ".." || strings.HasPrefix(rel, "../") || path.IsAbs(rel) {
			return fmt.Errorf("SHA256SUMS 含不安全路径 %q", entry.name)
		}
		full, err := safeJoinStaging(stagingDir, rel)
		if err != nil {
			return err
		}
		st, err := os.Stat(full)
		if err != nil || st.IsDir() {
			return fmt.Errorf("SHA256SUMS 列出的文件不存在：%s", entry.name)
		}
		got, err := sha256File(full)
		if err != nil {
			return fmt.Errorf("计算 %s 的 sha256 失败：%v", entry.name, err)
		}
		if !strings.EqualFold(got, entry.hash) {
			return fmt.Errorf("sha256 不匹配：%s（期望 %s，实际 %s）", entry.name, entry.hash, got)
		}
		listed[rel] = true
	}

	if strict {
		var unlisted []string
		err := filepath.Walk(stagingDir, func(p string, info os.FileInfo, err error) error {
			if err != nil {
				return err
			}
			if info.IsDir() {
				return nil
			}
			rel, err := filepath.Rel(stagingDir, p)
			if err != nil {
				return err
			}
			rel = filepath.ToSlash(rel)
			if rel == "SHA256SUMS" {
				return nil
			}
			if !listed[rel] {
				unlisted = append(unlisted, rel)
			}
			return nil
		})
		if err != nil {
			return err
		}
		if len(unlisted) > 0 {
			sort.Strings(unlisted)
			return fmt.Errorf("SHA256SUMS 没有覆盖这些文件：%s", strings.Join(unlisted, ", "))
		}
	}
	return nil
}
