// Package installer installs everything hlko needs on an Ubuntu host:
//
//	/usr/local/bin/firecracker, /usr/local/bin/jailer   (official release, checksum verified)
//	/var/lib/fc-launcher/vmlinux                        (Firecracker CI guest kernel)
//	/var/lib/fc-launcher/rootfs.d/                      (latest Ubuntu LTS tree, from the official cloud-image rootfs tarball)
//	/var/lib/fc-launcher/rootfs.min-mib                 (smallest disk the tree fits on)
//	/var/lib/fc-launcher/vms/                           (empty; populated by the launcher)
//
// The root filesystem is kept as a directory tree, not a fixed-size image: the
// launcher builds each microVM's ext4 disk at exactly the size the user asks for.
//
// It is idempotent, takes a lock, verifies every download, and replaces files atomically.
// Requires Go 1.25+ (uses os.Root to keep rootfs customisation inside the image tree).
package installer

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/md5"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const (
	kernelName     = "vmlinux"
	rootfsName     = "rootfs.ext4" // legacy fixed-size image, removed on install
	rootfsTreeName = "rootfs.d"
	rootfsMinName  = "min-mib"
	vmsDirName     = "vms"
	manifest       = ".installed.json"
	// Path-style URL: the bucket name contains dots, so the virtual-hosted form
	// (spec.ccfc.min.s3.amazonaws.com) fails TLS verification.
	ciBucket  = "https://s3.amazonaws.com/spec.ccfc.min/"
	fcRepoURL = "https://github.com/firecracker-microvm/firecracker/releases"
)

type config struct {
	dir           string
	binDir        string
	fcVersion     string
	kernelSeries  string
	ubuntuRelease string
	rootfsURL     string
	rootfsSHA256  string
	rootfsSizeMiB int
	components    string
	autologin     bool
	force         bool
}

type arch struct{ fc, ubuntu string }

type component struct {
	Version string `json:"version"`
	URL     string `json:"url"`
	SHA256  string `json:"sha256,omitempty"`
}

type installRecord struct {
	InstalledAt time.Time  `json:"installed_at"`
	Arch        string     `json:"arch"`
	Firecracker *component `json:"firecracker,omitempty"`
	Kernel      *component `json:"kernel,omitempty"`
	Rootfs      *component `json:"rootfs,omitempty"`
}

// Options configures Run. Empty strings select defaults (latest versions).
type Options struct {
	Dir           string // state directory, default /var/lib/fc-launcher
	BinDir        string // where firecracker and jailer go, default /usr/local/bin
	FCVersion     string // Firecracker release tag, e.g. v1.13.1
	KernelSeries  string // guest kernel series, e.g. 6.1
	UbuntuRelease string // Ubuntu codename, e.g. noble
	Components    string // comma separated subset of: firecracker,kernel,rootfs
	Force         bool   // reinstall even if present
}

// Run installs the requested components. It must run as root and logs progress
// through the default slog logger.
func Run(ctx context.Context, o Options) error {
	cfg := config{
		dir: o.Dir, binDir: o.BinDir, fcVersion: o.FCVersion, kernelSeries: o.KernelSeries,
		ubuntuRelease: o.UbuntuRelease, components: o.Components, autologin: true, force: o.Force,
	}
	if cfg.dir == "" {
		cfg.dir = "/var/lib/fc-launcher"
	}
	if cfg.binDir == "" {
		cfg.binDir = "/usr/local/bin"
	}
	if cfg.components == "" {
		cfg.components = "firecracker,kernel,rootfs"
	}
	return run(ctx, &cfg)
}

func run(ctx context.Context, cfg *config) error {
	if os.Geteuid() != 0 {
		return errors.New("must run as root (try: sudo hlko install)")
	}
	a, err := detectArch()
	if err != nil {
		return err
	}
	preflight()

	want := map[string]bool{}
	for _, c := range strings.Split(cfg.components, ",") {
		c = strings.TrimSpace(c)
		switch c {
		case "firecracker", "kernel", "rootfs":
			want[c] = true
		case "":
		default:
			return fmt.Errorf("unknown component %q", c)
		}
	}
	if want["rootfs"] {
		if err := needTools("tar", "xz", "mkfs.ext4", "e2fsck"); err != nil {
			return err
		}
	}
	if cfg.rootfsURL != "" && cfg.rootfsSHA256 == "" {
		return errors.New("-rootfs-url requires -rootfs-sha256")
	}

	// Directory layout.
	if err := os.MkdirAll(filepath.Join(cfg.dir, vmsDirName), 0o755); err != nil {
		return err
	}
	unlock, err := lockDir(cfg.dir)
	if err != nil {
		return err
	}
	defer unlock()

	// Clean leftovers of a previous interrupted run (we hold the lock).
	if stale, _ := filepath.Glob(filepath.Join(cfg.dir, ".work-*")); len(stale) > 0 {
		for _, s := range stale {
			_ = os.RemoveAll(s)
		}
	}
	work, err := os.MkdirTemp(cfg.dir, ".work-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(work)

	rec := loadRecord(cfg.dir)
	rec.Arch = a.fc

	if want["firecracker"] {
		c, err := installFirecracker(ctx, cfg, a, work)
		if err != nil {
			return fmt.Errorf("firecracker: %w", err)
		}
		rec.Firecracker = c
	}
	if want["kernel"] {
		c, err := installKernel(ctx, cfg, a, work, rec.Firecracker)
		if err != nil {
			return fmt.Errorf("kernel: %w", err)
		}
		if c != nil {
			rec.Kernel = c
		}
	}
	if want["rootfs"] {
		c, err := installRootfs(ctx, cfg, a, work)
		if err != nil {
			return fmt.Errorf("rootfs: %w", err)
		}
		if c != nil {
			rec.Rootfs = c
		}
	}

	rec.InstalledAt = time.Now().UTC()
	if err := saveRecord(cfg.dir, rec); err != nil {
		slog.Warn("could not write install record", "err", err)
	}

	fmt.Printf("\nDone.\n  %s/%s\n  %s/%s\n  %s/%s/\n  %s/firecracker, %s/jailer\n",
		cfg.dir, kernelName, cfg.dir, "templates", cfg.dir, vmsDirName, cfg.binDir, cfg.binDir)
	return nil
}

// ---------------------------------------------------------------- preflight

func detectArch() (arch, error) {
	switch runtime.GOARCH {
	case "amd64":
		return arch{"x86_64", "amd64"}, nil
	case "arm64":
		return arch{"aarch64", "arm64"}, nil
	}
	return arch{}, fmt.Errorf("unsupported architecture %s (Firecracker supports x86_64 and aarch64)", runtime.GOARCH)
}

func preflight() {
	if b, err := os.ReadFile("/etc/os-release"); err == nil {
		if !strings.Contains(string(b), "ID=ubuntu") && !strings.Contains(string(b), "ID_LIKE=ubuntu") &&
			!strings.Contains(string(b), "ID=debian") {
			slog.Warn("this installer targets Ubuntu; continuing anyway")
		}
	}
	if _, err := os.Stat("/dev/kvm"); err != nil {
		slog.Warn("/dev/kvm not found: Firecracker needs KVM (enable virtualisation / nested virtualisation, `modprobe kvm_intel|kvm_amd`)")
	}
}

func needTools(names ...string) error {
	var missing []string
	for _, n := range names {
		if _, err := exec.LookPath(n); err != nil {
			missing = append(missing, n)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("missing tools: %s (install with: apt-get install -y tar xz-utils e2fsprogs)", strings.Join(missing, ", "))
	}
	return nil
}

func lockDir(dir string) (func(), error) {
	f, err := os.OpenFile(filepath.Join(dir, ".lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, errors.New("another fc-install (or the launcher) holds the lock on " + dir)
	}
	return func() { _ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN); f.Close() }, nil
}

func loadRecord(dir string) *installRecord {
	rec := &installRecord{}
	if b, err := os.ReadFile(filepath.Join(dir, manifest)); err == nil {
		_ = json.Unmarshal(b, rec)
	}
	return rec
}

func saveRecord(dir string, rec *installRecord) error {
	b, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return err
	}
	return atomicWrite(filepath.Join(dir, manifest), append(b, '\n'), 0o644)
}

func atomicWrite(dst string, data []byte, mode os.FileMode) error {
	tmp := dst + ".new"
	if err := os.WriteFile(tmp, data, mode); err != nil {
		return err
	}
	return os.Rename(tmp, dst)
}

// ---------------------------------------------------------------- firecracker

func installFirecracker(ctx context.Context, cfg *config, a arch, work string) (*component, error) {
	tag := cfg.fcVersion
	if tag == "" {
		var err error
		if tag, err = latestFirecracker(ctx); err != nil {
			return nil, err
		}
	}
	if !strings.HasPrefix(tag, "v") {
		tag = "v" + tag
	}
	if !regexp.MustCompile(`^v\d+\.\d+\.\d+$`).MatchString(tag) {
		return nil, fmt.Errorf("invalid Firecracker version %q", tag)
	}

	fcBin := filepath.Join(cfg.binDir, "firecracker")
	jailerBin := filepath.Join(cfg.binDir, "jailer")
	base := fmt.Sprintf("%s/download/%s/firecracker-%s-%s.tgz", fcRepoURL, tag, tag, a.fc)
	comp := &component{Version: tag, URL: base}

	if !cfg.force && binaryHasVersion(fcBin, tag) && fileExists(jailerBin) {
		slog.Info("firecracker already installed", "version", tag)
		return comp, nil
	}

	slog.Info("installing firecracker", "version", tag, "arch", a.fc)
	tgz := filepath.Join(work, "firecracker.tgz")
	h := sha256.New()
	if err := download(ctx, base, tgz, h); err != nil {
		return nil, err
	}
	got := hex.EncodeToString(h.Sum(nil))
	sums, err := fetchBytes(ctx, base+".sha256.txt", 64<<10)
	if err != nil {
		return nil, fmt.Errorf("fetch checksum: %w", err)
	}
	fields := strings.Fields(string(sums))
	if len(fields) == 0 || !strings.EqualFold(fields[0], got) {
		return nil, fmt.Errorf("sha256 mismatch for %s (got %s)", path.Base(base), got)
	}
	comp.SHA256 = got

	wantFiles := map[string]string{
		fmt.Sprintf("firecracker-%s-%s", tag, a.fc): fcBin,
		fmt.Sprintf("jailer-%s-%s", tag, a.fc):      jailerBin,
	}
	if err := extractBinaries(tgz, work, wantFiles); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(cfg.binDir, 0o755); err != nil {
		return nil, err
	}
	for name, dst := range wantFiles {
		if err := installFile(filepath.Join(work, name), dst, 0o755); err != nil {
			return nil, err
		}
	}
	if !binaryHasVersion(fcBin, tag) {
		return nil, fmt.Errorf("installed %s does not report version %s", fcBin, tag)
	}
	slog.Info("firecracker installed", "path", fcBin)
	return comp, nil
}

func latestFirecracker(ctx context.Context) (string, error) {
	c := *httpc
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	var tag string
	err := retry(ctx, "latest firecracker", func() error {
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, fcRepoURL+"/latest", nil)
		req.Header.Set("User-Agent", userAgent)
		resp, err := c.Do(req)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		loc := resp.Header.Get("Location")
		if resp.StatusCode < 300 || resp.StatusCode > 399 || loc == "" {
			return &statusError{fcRepoURL + "/latest", resp.StatusCode}
		}
		tag = path.Base(loc)
		return nil
	})
	if err != nil {
		return "", err
	}
	if !regexp.MustCompile(`^v\d+\.\d+\.\d+$`).MatchString(tag) {
		return "", fmt.Errorf("unexpected latest release tag %q", tag)
	}
	return tag, nil
}

// extractBinaries pulls only the named regular files out of the tgz (matched by base name,
// so archive paths can never escape the work directory).
func extractBinaries(tgz, work string, want map[string]string) error {
	f, err := os.Open(tgz)
	if err != nil {
		return err
	}
	defer f.Close()
	zr, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	defer zr.Close()
	tr := tar.NewReader(zr)
	found := map[string]bool{}
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		name := path.Base(hdr.Name)
		if hdr.Typeflag != tar.TypeReg {
			continue
		}
		if _, ok := want[name]; !ok {
			continue
		}
		out, err := os.OpenFile(filepath.Join(work, name), os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o755)
		if err != nil {
			return err
		}
		if _, err := io.Copy(out, tr); err != nil {
			out.Close()
			return err
		}
		if err := out.Close(); err != nil {
			return err
		}
		found[name] = true
	}
	for name := range want {
		if !found[name] {
			return fmt.Errorf("%s not found in release archive", name)
		}
	}
	return nil
}

func binaryHasVersion(bin, tag string) bool {
	out, err := exec.Command(bin, "--version").Output()
	return err == nil && strings.Contains(string(out), tag)
}

// installFile copies src next to dst and renames over it, so a running binary is never truncated.
func installFile(src, dst string, mode os.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	tmp := dst + ".new"
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		os.Remove(tmp)
		return err
	}
	if err := out.Sync(); err != nil {
		out.Close()
		os.Remove(tmp)
		return err
	}
	if err := out.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	if err := os.Chmod(tmp, mode); err != nil {
		os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, dst)
}

// ---------------------------------------------------------------- kernel

type s3List struct {
	Contents []struct {
		Key  string `xml:"Key"`
		ETag string `xml:"ETag"`
	} `xml:"Contents"`
	Truncated bool   `xml:"IsTruncated"`
	Next      string `xml:"NextContinuationToken"`
}

var kernelKeyRe = regexp.MustCompile(`/vmlinux-(\d+\.\d+\.\d+)$`)

func installKernel(ctx context.Context, cfg *config, a arch, work string, fc *component) (*component, error) {
	dst := filepath.Join(cfg.dir, kernelName)
	if !cfg.force && fileExists(dst) {
		slog.Info("kernel already present, skipping (use -force to replace)", "path", dst)
		return nil, nil
	}

	// CI artifacts are published per Firecracker major.minor; walk back if the newest has none.
	major, minor := 1, 10
	if fc != nil {
		if m := regexp.MustCompile(`^v(\d+)\.(\d+)\.`).FindStringSubmatch(fc.Version); m != nil {
			major, _ = strconv.Atoi(m[1])
			minor, _ = strconv.Atoi(m[2])
		}
	}
	var key, etag, ver string
	for m := minor; m >= 0 && m > minor-8; m-- {
		prefix := fmt.Sprintf("firecracker-ci/v%d.%d/%s/vmlinux-", major, m, a.fc)
		k, e, v, err := pickKernel(ctx, prefix, cfg.kernelSeries)
		if err != nil {
			return nil, err
		}
		if k != "" {
			key, etag, ver = k, e, v
			break
		}
	}
	if key == "" {
		return nil, errors.New("no guest kernel found in the Firecracker CI bucket (try -kernel-series)")
	}

	src := ciBucket + key
	slog.Info("installing kernel", "version", ver, "url", src)
	tmp := filepath.Join(work, kernelName)
	sh, mh := sha256.New(), md5.New()
	if err := download(ctx, src, tmp, sh, mh); err != nil {
		return nil, err
	}
	// Single-part S3 objects have ETag == MD5.
	if e := strings.Trim(etag, `"`); len(e) == 32 && !strings.Contains(e, "-") {
		if got := hex.EncodeToString(mh.Sum(nil)); !strings.EqualFold(got, e) {
			return nil, fmt.Errorf("kernel md5 mismatch: got %s want %s", got, e)
		}
	}
	if err := checkELF(tmp); err != nil {
		return nil, err
	}
	if err := os.Chmod(tmp, 0o644); err != nil {
		return nil, err
	}
	if err := os.Rename(tmp, dst); err != nil {
		return nil, err
	}
	return &component{Version: ver, URL: src, SHA256: hex.EncodeToString(sh.Sum(nil))}, nil
}

func pickKernel(ctx context.Context, prefix, series string) (key, etag, ver string, err error) {
	token := ""
	for {
		q := "?list-type=2&prefix=" + url.QueryEscape(prefix)
		if token != "" {
			q += "&continuation-token=" + url.QueryEscape(token)
		}
		var res s3List
		body, ferr := fetchBytes(ctx, ciBucket+q, 8<<20)
		if ferr != nil {
			return "", "", "", ferr
		}
		if xerr := xml.Unmarshal(body, &res); xerr != nil {
			return "", "", "", fmt.Errorf("parse kernel listing: %w", xerr)
		}
		for _, c := range res.Contents {
			m := kernelKeyRe.FindStringSubmatch(c.Key)
			if m == nil {
				continue
			}
			if series != "" && !strings.HasPrefix(m[1], series+".") {
				continue
			}
			if ver == "" || cmpVersion(m[1], ver) > 0 {
				key, etag, ver = c.Key, c.ETag, m[1]
			}
		}
		if !res.Truncated || res.Next == "" {
			return key, etag, ver, nil
		}
		token = res.Next
	}
}

func checkELF(p string) error {
	f, err := os.Open(p)
	if err != nil {
		return err
	}
	defer f.Close()
	magic := make([]byte, 4)
	if _, err := io.ReadFull(f, magic); err != nil || !bytes.Equal(magic, []byte("\x7fELF")) {
		return errors.New("downloaded kernel is not an ELF image")
	}
	return nil
}

// ---------------------------------------------------------------- rootfs (Ubuntu LTS)

func installRootfs(ctx context.Context, cfg *config, a arch, work string) (*component, error) {
	tplRoot := filepath.Join(cfg.dir, "templates")
	if !cfg.force && hasTemplates(cfg.dir) {
		slog.Info("an OS template is already present, skipping (use -force to add or replace one)", "dir", tplRoot)
		return nil, nil
	}

	var tarURL, wantSum, label string
	if cfg.rootfsURL != "" {
		tarURL, wantSum, label = cfg.rootfsURL, strings.ToLower(cfg.rootfsSHA256), "custom"
	} else {
		codename, version := cfg.ubuntuRelease, ""
		if codename == "" {
			var err error
			if codename, version, err = latestLTS(ctx); err != nil {
				return nil, err
			}
		}
		label = "ubuntu-" + codename
		if version != "" {
			label = "ubuntu-" + version + "-" + codename
		}
		dir := fmt.Sprintf("https://cloud-images.ubuntu.com/%s/current", codename)
		file := fmt.Sprintf("%s-server-cloudimg-%s-root.tar.xz", codename, a.ubuntu)
		tarURL = dir + "/" + file
		sums, err := fetchBytes(ctx, dir+"/SHA256SUMS", 1<<20)
		if err != nil {
			return nil, fmt.Errorf("fetch SHA256SUMS: %w", err)
		}
		for _, line := range strings.Split(string(sums), "\n") {
			f := strings.Fields(line)
			if len(f) == 2 && strings.TrimPrefix(f[1], "*") == file {
				wantSum = strings.ToLower(f[0])
			}
		}
		if wantSum == "" {
			return nil, fmt.Errorf("%s not listed in SHA256SUMS", file)
		}
	}

	label = sanitizeLabel(label)
	dst := filepath.Join(tplRoot, label, rootfsTreeName)
	slog.Info("downloading Ubuntu rootfs", "release", label, "url", tarURL)
	archive := filepath.Join(work, "rootfs.tar")
	h := sha256.New()
	if err := download(ctx, tarURL, archive, h); err != nil {
		return nil, err
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != wantSum {
		return nil, fmt.Errorf("rootfs sha256 mismatch: got %s want %s", got, wantSum)
	}

	tree := filepath.Join(work, "tree")
	if err := os.Mkdir(tree, 0o755); err != nil {
		return nil, err
	}
	slog.Info("extracting rootfs")
	if err := runCmd(ctx, "tar", "-xpf", archive, "-C", tree, "--numeric-owner", "--xattrs", "--xattrs-include=*"); err != nil {
		return nil, err
	}
	_ = os.Remove(archive)

	if err := customizeRootfs(tree, cfg.autologin); err != nil {
		return nil, fmt.Errorf("customise rootfs: %w", err)
	}

	used, err := treeSize(tree)
	if err != nil {
		return nil, err
	}
	// The image is built next to the extracted tree, so the disk must hold both.
	var st syscall.Statfs_t
	if err := syscall.Statfs(work, &st); err == nil {
		free := int64(st.Bavail) * int64(st.Bsize)
		if need := used + 128<<20; free < need {
			return nil, fmt.Errorf("not enough free disk space in %s: need ~%d MiB more to build the image, have %d MiB (grow the volume or use -dir on a larger disk)",
				cfg.dir, need>>20, free>>20)
		}
	}
	// Smallest disk the tree fits on. Prove it with a trial build at that size, growing
	// the estimate if mkfs reports it is too small, so the launcher can trust the number.
	minMiB := int(used*115/100>>20) + 96
	if minMiB < 512 {
		minMiB = 512
	}
	trial := filepath.Join(work, "trial.ext4")
	for attempt := 0; ; attempt++ {
		slog.Info("verifying minimum disk size", "size_mib", minMiB)
		err := buildImage(ctx, tree, trial, minMiB)
		_ = os.Remove(trial)
		if err == nil {
			break
		}
		if attempt == 3 {
			return nil, fmt.Errorf("image does not fit even at %d MiB: %w", minMiB, err)
		}
		minMiB += minMiB/10 + 32
	}

	// Swap the new tree in and record the minimum size next to it.
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return nil, err
	}
	old := dst + ".old"
	_ = os.RemoveAll(old)
	if dirExists(dst) {
		if err := os.Rename(dst, old); err != nil {
			return nil, err
		}
	}
	if err := os.Rename(tree, dst); err != nil {
		return nil, err
	}
	_ = os.RemoveAll(old)
	if err := atomicWrite(filepath.Join(tplRoot, label, rootfsMinName), []byte(strconv.Itoa(minMiB)+"\n"), 0o644); err != nil {
		return nil, err
	}
	_ = syncDir(cfg.dir)
	slog.Info("rootfs ready", "path", dst, "min_disk_mib", minMiB)
	return &component{Version: label, URL: tarURL, SHA256: wantSum}, nil
}

// latestLTS reads Canonical's meta-release-lts and returns the newest supported LTS.
func latestLTS(ctx context.Context) (codename, version string, err error) {
	b, err := fetchBytes(ctx, "https://changelogs.ubuntu.com/meta-release-lts", 8<<20)
	if err != nil {
		return "", "", fmt.Errorf("resolve latest LTS: %w", err)
	}
	verRe := regexp.MustCompile(`^\d+\.\d+`)
	for _, block := range strings.Split(strings.ReplaceAll(string(b), "\r\n", "\n"), "\n\n") {
		f := map[string]string{}
		for _, line := range strings.Split(block, "\n") {
			if k, v, ok := strings.Cut(line, ": "); ok {
				f[strings.TrimSpace(k)] = strings.TrimSpace(v)
			}
		}
		v := verRe.FindString(f["Version"])
		if f["Supported"] != "1" || f["Dist"] == "" || v == "" {
			continue
		}
		if version == "" || cmpVersion(v, version) > 0 {
			codename, version = f["Dist"], v
		}
	}
	if codename == "" {
		return "", "", errors.New("could not determine latest Ubuntu LTS (use -ubuntu-release)")
	}
	slog.Info("latest Ubuntu LTS", "version", version, "codename", codename)
	return codename, version, nil
}

const firstbootUnit = `[Unit]
Description=Generate SSH host keys on first boot
Before=ssh.service ssh.socket
ConditionFileNotEmpty=!/etc/ssh/ssh_host_ed25519_key

[Service]
Type=oneshot
ExecStart=/usr/bin/ssh-keygen -A

[Install]
WantedBy=multi-user.target
`

// customizeRootfs adapts the cloud image for Firecracker. Everything goes through os.Root so
// a hostile symlink inside the tree can never redirect a write to the host.
func customizeRootfs(tree string, autologin bool) error {
	r, err := os.OpenRoot(tree)
	if err != nil {
		return err
	}
	defer r.Close()

	write := func(p, content string) error {
		if err := r.MkdirAll(path.Dir(p), 0o755); err != nil {
			return err
		}
		return r.WriteFile(p, []byte(content), 0o644)
	}
	link := func(target, p string) error {
		if err := r.MkdirAll(path.Dir(p), 0o755); err != nil {
			return err
		}
		_ = r.Remove(p)
		return r.Symlink(target, p)
	}

	steps := []error{
		write("etc/fstab", "/dev/vda\t/\text4\tdefaults,noatime\t0 1\n"),
		write("etc/hostname", "fc-vm\n"),
		write("etc/machine-id", ""), // regenerated on first boot -> unique per VM
		write("etc/cloud/cloud-init.disabled", ""),
		write("etc/systemd/resolved.conf.d/fc.conf", "[Resolve]\nDNS=1.1.1.1 8.8.8.8\nFallbackDNS=9.9.9.9\n"),
		write("etc/systemd/system/fc-firstboot.service", firstbootUnit),
		link("/etc/systemd/system/fc-firstboot.service", "etc/systemd/system/multi-user.target.wants/fc-firstboot.service"),
	}
	if autologin {
		steps = append(steps, write("etc/systemd/system/serial-getty@ttyS0.service.d/autologin.conf",
			"[Service]\nExecStart=\nExecStart=-/sbin/agetty --autologin root --noclear %I $TERM\n"))
	}
	for _, e := range steps {
		if e != nil {
			return e
		}
	}

	// Firecracker boots an external kernel, so drop the image's own kernel, initrd, modules and
	// firmware (hundreds of MiB) and the apt list caches.
	for _, p := range []string{"usr/lib/modules", "usr/lib/firmware"} {
		if err := r.RemoveAll(p); err != nil {
			return err
		}
		if err := r.MkdirAll(p, 0o755); err != nil {
			return err
		}
	}
	for _, pat := range []string{"boot/*", "var/lib/apt/lists/*_*"} {
		matches, _ := fs.Glob(r.FS(), pat)
		for _, m := range matches {
			if err := r.RemoveAll(m); err != nil {
				return err
			}
		}
	}

	// Never ship host keys inside a base image.
	keys, _ := fs.Glob(r.FS(), "etc/ssh/ssh_host_*")
	for _, k := range keys {
		_ = r.Remove(k)
	}
	return nil
}

func treeSize(root string) (int64, error) {
	var total int64
	err := filepath.WalkDir(root, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		total += 4096 // inode / directory block overhead
		if d.Type().IsRegular() {
			if info, err := d.Info(); err == nil {
				total += info.Size()
			}
		}
		return nil
	})
	return total, err
}

// ---------------------------------------------------------------- http helpers

const userAgent = "fc-install/1.0"

var httpc = func() *http.Client {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.ResponseHeaderTimeout = 30 * time.Second
	return &http.Client{Transport: t}
}()

type statusError struct {
	url  string
	code int
}

func (e *statusError) Error() string { return fmt.Sprintf("GET %s: HTTP %d", e.url, e.code) }

func retry(ctx context.Context, what string, fn func() error) error {
	var err error
	for attempt := 1; attempt <= 4; attempt++ {
		if err = fn(); err == nil {
			return nil
		}
		var se *statusError
		if ctx.Err() != nil || (errors.As(err, &se) && se.code >= 400 && se.code < 500 && se.code != 429) {
			return err
		}
		slog.Warn("retrying", "what", what, "attempt", attempt, "err", err)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Duration(attempt) * 2 * time.Second):
		}
	}
	return err
}

func doGet(ctx context.Context, u string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", userAgent)
	resp, err := httpc.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, &statusError{u, resp.StatusCode}
	}
	return resp, nil
}

func fetchBytes(ctx context.Context, u string, limit int64) ([]byte, error) {
	var out []byte
	err := retry(ctx, u, func() error {
		resp, err := doGet(ctx, u)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		out, err = io.ReadAll(io.LimitReader(resp.Body, limit))
		return err
	})
	return out, err
}

// download streams u to dest (mode 0600), feeding every hash; hashes are reset on each attempt.
func download(ctx context.Context, u, dest string, hs ...hash.Hash) error {
	return retry(ctx, u, func() error {
		for _, h := range hs {
			h.Reset()
		}
		resp, err := doGet(ctx, u)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		f, err := os.OpenFile(dest, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
		if err != nil {
			return err
		}
		ws := []io.Writer{f, &progress{name: path.Base(u), total: resp.ContentLength}}
		for _, h := range hs {
			ws = append(ws, h)
		}
		n, err := io.Copy(io.MultiWriter(ws...), resp.Body)
		if err == nil && resp.ContentLength > 0 && n != resp.ContentLength {
			err = io.ErrUnexpectedEOF
		}
		if err == nil {
			err = f.Sync()
		}
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		return err
	})
}

type progress struct {
	name  string
	total int64
	n     int64
	next  int64
}

func (p *progress) Write(b []byte) (int, error) {
	p.n += int64(len(b))
	step := int64(32 << 20)
	if p.total > 0 {
		step = p.total / 10
	}
	if step > 0 && p.n >= p.next {
		if p.total > 0 {
			slog.Info("downloading", "file", p.name, "progress", fmt.Sprintf("%d%%", p.n*100/p.total))
		} else {
			slog.Info("downloading", "file", p.name, "mib", p.n>>20)
		}
		p.next = p.n + step
	}
	return len(b), nil
}

// ---------------------------------------------------------------- misc

func runCmd(ctx context.Context, name string, args ...string) error {
	cmd := exec.CommandContext(ctx, name, args...)
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%s %s: %w\n%s", name, strings.Join(args, " "), err, strings.TrimSpace(out.String()))
	}
	return nil
}

// buildImage creates a sparse ext4 image of sizeMiB populated from tree and checks it.
func buildImage(ctx context.Context, tree, img string, sizeMiB int) error {
	f, err := os.OpenFile(img, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	if err := f.Truncate(int64(sizeMiB) << 20); err != nil { // sparse
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := runCmd(ctx, "mkfs.ext4", "-F", "-q", "-L", "fc-rootfs", "-m", "1", "-i", "8192",
		"-E", "root_owner=0:0", "-d", tree, img); err != nil {
		return err
	}
	if err := runCmd(ctx, "e2fsck", "-f", "-n", img); err != nil {
		return fmt.Errorf("filesystem check failed: %w", err)
	}
	return nil
}

// hasTemplates reports whether any OS template (or the older single rootfs tree) is installed.
func hasTemplates(dir string) bool {
	if m, _ := filepath.Glob(filepath.Join(dir, "templates", "*", rootfsTreeName)); len(m) > 0 {
		return true
	}
	return dirExists(filepath.Join(dir, rootfsTreeName))
}

var invalidLabelChars = regexp.MustCompile(`[^a-z0-9._-]+`)

// sanitizeLabel makes a template name safe for paths and for the launcher.
func sanitizeLabel(s string) string {
	s = strings.Trim(invalidLabelChars.ReplaceAllString(strings.ToLower(s), "-"), "-._")
	if len(s) > 60 {
		s = s[:60]
	}
	if s == "" {
		return "custom"
	}
	return s
}

func dirExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.IsDir()
}

func fileExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.Mode().IsRegular()
}

func syncDir(p string) error {
	d, err := os.Open(p)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}

func cmpVersion(a, b string) int {
	pa, pb := strings.Split(a, "."), strings.Split(b, ".")
	for i := 0; i < len(pa) || i < len(pb); i++ {
		var x, y int
		if i < len(pa) {
			x, _ = strconv.Atoi(pa[i])
		}
		if i < len(pb) {
			y, _ = strconv.Atoi(pb[i])
		}
		if x != y {
			if x > y {
				return 1
			}
			return -1
		}
	}
	return 0
}
