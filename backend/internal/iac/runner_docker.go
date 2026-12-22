package iac

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/filters"
	"github.com/docker/docker/api/types/mount"
	"github.com/docker/docker/api/types/network"
	"github.com/docker/docker/client"
	"github.com/docker/docker/pkg/stdcopy"
	"github.com/docker/go-units"
)

// The docker runner gives every operation its own throwaway container:
//
//   - a copy of the repository (never the server's clone: no .git, nothing of
//     other projects), in an anonymous volume removed with the container;
//   - a non-root user, no Linux capabilities, no-new-privileges, a
//     read-only root filesystem (only /work and a small /tmp are writable);
//   - memory, CPU and process limits;
//   - its own network (TOWERCRANE_RUNNER_NETWORK) that should reach the
//     internet (cloud APIs, provider registries, state backends) but not
//     TowerCrane's database or API;
//   - only the operation's environment (cloud credentials, TF_VAR_*), never
//     the server's.
//
// Commands of the operation run in it one after the other (init, plan,
// show...) and the container is removed when the operation ends. Containers
// carry the label towercrane.runner=1, so the ones left behind by a crash
// are removed when TowerCrane starts (Cleanup).
//
// TowerCrane talks to Docker through DOCKER_HOST; in docker-compose that is a
// socket proxy that only allows the calls this file makes.

const (
	labelRunner   = "towercrane.runner"
	labelSession  = "towercrane.session"
	labelInstance = "towercrane.instance"
	// labelEngines is on the runner image: the list it was built with.
	labelEngines = "towercrane.engines"
	workDir      = "/work"
	repoDir      = workDir + "/repo"
	planDir      = workDir + "/plan"
	// homeDir is $HOME: engines and Terragrunt keep caches there (the aws
	// provider alone is ~700 MB), so it lives on the work volume, not in
	// the small /tmp.
	homeDir = workDir + "/home"
)

// DockerConfig configures the docker runner (TOWERCRANE_RUNNER_* variables).
type DockerConfig struct {
	// Image has the engines of TOWERCRANE_ENGINES on PATH,
	// a non-root user and a /work directory it owns (see runner.Dockerfile).
	Image string
	// Network the containers join. Create it apart from TowerCrane's own.
	Network string
	// User is uid:gid inside the container (the image's runner user).
	User     string
	Memory   int64   // bytes
	CPUs     float64 // cores
	Pids     int64   // processes and threads
	TmpBytes int64   // size of the /tmp tmpfs
	// Instance identifies this TowerCrane (one per database). Its sandboxes
	// carry it, so cleaning up never touches another TowerCrane's on the
	// same Docker host.
	Instance string
}

// DockerConfigFromEnv reads TOWERCRANE_RUNNER_IMAGE, _NETWORK, _USER,
// _MEMORY (e.g. 2g), _CPUS (e.g. 2), _PIDS and _TMP_SIZE.
func DockerConfigFromEnv() (DockerConfig, error) {
	cfg := DockerConfig{
		Image:   envOr("TOWERCRANE_RUNNER_IMAGE", "towercrane-runner:latest"),
		Network: envOr("TOWERCRANE_RUNNER_NETWORK", "towercrane-runner"),
		User:    envOr("TOWERCRANE_RUNNER_USER", "10001:10001"),
	}
	var err error
	if cfg.Memory, err = units.RAMInBytes(envOr("TOWERCRANE_RUNNER_MEMORY", "2g")); err != nil {
		return cfg, fmt.Errorf("TOWERCRANE_RUNNER_MEMORY: %w", err)
	}
	if cfg.TmpBytes, err = units.RAMInBytes(envOr("TOWERCRANE_RUNNER_TMP_SIZE", "512m")); err != nil {
		return cfg, fmt.Errorf("TOWERCRANE_RUNNER_TMP_SIZE: %w", err)
	}
	if cfg.CPUs, err = strconv.ParseFloat(envOr("TOWERCRANE_RUNNER_CPUS", "2"), 64); err != nil || cfg.CPUs <= 0 {
		return cfg, fmt.Errorf("TOWERCRANE_RUNNER_CPUS: want a positive number of cores")
	}
	if cfg.Pids, err = strconv.ParseInt(envOr("TOWERCRANE_RUNNER_PIDS", "1024"), 10, 64); err != nil || cfg.Pids <= 0 {
		return cfg, fmt.Errorf("TOWERCRANE_RUNNER_PIDS: want a positive number")
	}
	return cfg, nil
}

func envOr(name, def string) string {
	if v := strings.TrimSpace(os.Getenv(name)); v != "" {
		return v
	}
	return def
}

// DockerRunner runs each operation in its own container.
type DockerRunner struct {
	cfg DockerConfig
	cli *client.Client
	uid int
	gid int
	// started: sandboxes created after it belong to this process.
	started time.Time
}

// NewDockerRunner connects to Docker as DOCKER_HOST (and DOCKER_* TLS
// variables) say.
func NewDockerRunner(cfg DockerConfig) (*DockerRunner, error) {
	uid, gid, err := parseUser(cfg.User)
	if err != nil {
		return nil, err
	}
	cli, err := client.NewClientWithOpts(client.FromEnv, client.WithAPIVersionNegotiation())
	if err != nil {
		return nil, fmt.Errorf("docker runner: %w", err)
	}
	if cfg.Instance == "" {
		return nil, errors.New("docker runner: an instance ID is required")
	}
	return &DockerRunner{cfg: cfg, cli: cli, uid: uid, gid: gid, started: time.Now()}, nil
}

func parseUser(u string) (int, int, error) {
	a, b, ok := strings.Cut(u, ":")
	uid, err1 := strconv.Atoi(a)
	gid, err2 := strconv.Atoi(b)
	if !ok || err1 != nil || err2 != nil || uid == 0 {
		return 0, 0, fmt.Errorf("TOWERCRANE_RUNNER_USER=%q: want a non-root numeric uid:gid", u)
	}
	return uid, gid, nil
}

func (r *DockerRunner) Name() string { return "docker" }

// Check verifies Docker answers, the image and network exist, and the image
// was built with these binaries (see runner.Dockerfile).
func (r *DockerRunner) Check(ctx context.Context, binaries []string) error {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if _, err := r.cli.Ping(ctx); err != nil {
		return fmt.Errorf("docker runner: Docker is not reachable (DOCKER_HOST): %w", err)
	}
	image, err := r.cli.ImageInspect(ctx, r.cfg.Image)
	if err != nil {
		return fmt.Errorf("docker runner: image %q not found; build it with: docker compose build runner (%w)", r.cfg.Image, err)
	}
	if image.Config != nil {
		if err := checkImageEngines(r.cfg.Image, image.Config.Labels, binaries); err != nil {
			return err
		}
	}
	if _, err := r.cli.NetworkInspect(ctx, r.cfg.Network, network.InspectOptions{}); err != nil {
		return fmt.Errorf("docker runner: network %q not found; create it with: docker network create %s (%w)", r.cfg.Network, r.cfg.Network, err)
	}
	return nil
}

// checkImageEngines compares the engines the image was built with (its label)
// with the ones needed. A custom image without the label isn't judged.
func checkImageEngines(image string, labels map[string]string, binaries []string) error {
	list, ok := labels[labelEngines]
	if !ok {
		return nil
	}
	built, err := ParseEngines(list)
	if err != nil {
		return fmt.Errorf("docker runner: image %q: label %s: %w", image, labelEngines, err)
	}
	if e, missing := built.missing(binaries); missing {
		if e.unlisted { // runner.Dockerfile doesn't install it: rebuilding wouldn't help
			return fmt.Errorf("docker runner: image %q doesn't have %s (it has %s); set TOWERCRANE_RUNNER_IMAGE to an image of your own that does, labeled %s",
				image, e.label, built, labelEngines)
		}
		return fmt.Errorf("docker runner: image %q was built without %s (it has %s); rebuild it with %q in %s: docker compose build runner",
			image, e.label, built, e.name, EnginesEnv)
	}
	return nil
}

// Cleanup removes sandboxes a previous process of this TowerCrane left
// behind (it crashed or was killed mid-operation). Call it at startup. It
// only touches this instance's sandboxes created before this process
// started: never another TowerCrane's, never one of its own operations.
func (r *DockerRunner) Cleanup(ctx context.Context) {
	list, err := r.cli.ContainerList(ctx, container.ListOptions{
		All: true, Filters: filters.NewArgs(
			filters.Arg("label", labelRunner+"=1"),
			filters.Arg("label", labelInstance+"="+r.cfg.Instance),
		),
	})
	if err != nil {
		log.Printf("docker runner: cleanup skipped: %v", err)
		return
	}
	for _, c := range list {
		if time.Unix(c.Created, 0).After(r.started) {
			continue
		}
		if err := r.cli.ContainerRemove(ctx, c.ID, container.RemoveOptions{Force: true, RemoveVolumes: true}); err == nil {
			log.Printf("docker runner: removed leftover container %s (session %s)", c.ID[:12], c.Labels[labelSession])
		}
	}
}

func (r *DockerRunner) Open(ctx context.Context, spec SessionSpec) (Session, error) {
	// Unique even if one operation opens two sessions (e.g. a retry).
	name := "towercrane-run-" + safeName(spec.ID) + "-" + strconv.FormatInt(time.Now().UnixNano()%1e6, 36)
	useInit := true
	created, err := r.cli.ContainerCreate(ctx,
		&container.Config{
			Image: r.cfg.Image,
			User:  r.cfg.User,
			// Idle until the operation's commands run in it with exec.
			Entrypoint: []string{"tail", "-f", "/dev/null"},
			Cmd:        nil,
			WorkingDir: workDir,
			Env:        []string{"HOME=" + homeDir, "CHECKPOINT_DISABLE=1"},
			Labels:     map[string]string{labelRunner: "1", labelSession: spec.ID, labelInstance: r.cfg.Instance},
		},
		&container.HostConfig{
			NetworkMode:    container.NetworkMode(r.cfg.Network),
			Init:           &useInit, // reaps provider processes
			CapDrop:        []string{"ALL"},
			SecurityOpt:    []string{"no-new-privileges:true"},
			ReadonlyRootfs: true,
			Tmpfs:          map[string]string{"/tmp": fmt.Sprintf("rw,nosuid,nodev,size=%d", r.cfg.TmpBytes)},
			// The copy of the repository lives in an anonymous volume, removed
			// with the container. The image's /work (owned by the runner
			// user) gives it its owner.
			Mounts: []mount.Mount{{Type: mount.TypeVolume, Target: workDir}},
			Resources: container.Resources{
				Memory:     r.cfg.Memory,
				MemorySwap: r.cfg.Memory, // no swap on top
				NanoCPUs:   int64(r.cfg.CPUs * 1e9),
				PidsLimit:  &r.cfg.Pids,
			},
		},
		nil, nil, name)
	if err != nil {
		return nil, fmt.Errorf("docker runner: failed to create the container: %w", err)
	}
	s := &dockerSession{r: r, id: created.ID, name: name}
	if err := r.cli.ContainerStart(ctx, created.ID, container.StartOptions{}); err != nil {
		s.Close()
		return nil, fmt.Errorf("docker runner: failed to start the container: %w", err)
	}
	// Streamed: the repository is never held in memory as a whole.
	pr, pw := io.Pipe()
	go func() { pw.CloseWithError(r.writeRepoArchive(pw, spec.RepoPath)) }()
	err = r.cli.CopyToContainer(ctx, created.ID, workDir, pr, container.CopyToContainerOptions{})
	pr.Close()
	if err != nil {
		s.Close()
		return nil, fmt.Errorf("docker runner: failed to copy the repository into the container: %w", err)
	}
	return s, nil
}

// skipDirs are never copied into a session: git history (credentials in
// remotes, other branches) and caches a local run may have left.
var skipDirs = map[string]bool{".git": true, ".terraform": true, ".terragrunt-cache": true}

// writeRepoArchive tars the repository clone as repo/ (plus an empty
// plan/), owned by the runner user so the engines can write in it
// (.terraform, .terraform.lock.hcl, .terragrunt-cache).
func (r *DockerRunner) writeRepoArchive(w io.Writer, root string) error {
	tw := tar.NewWriter(w)
	dir := func(name string) error {
		return tw.WriteHeader(&tar.Header{Typeflag: tar.TypeDir, Name: name + "/", Mode: 0o755, Uid: r.uid, Gid: r.gid, ModTime: time.Now()})
	}
	if err := dir("repo"); err != nil {
		return err
	}
	if err := dir("plan"); err != nil {
		return err
	}
	if err := dir("home"); err != nil {
		return err
	}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if p == root {
			return nil
		}
		rel, _ := filepath.Rel(root, p)
		name := path.Join("repo", filepath.ToSlash(rel))
		if d.IsDir() {
			if skipDirs[d.Name()] {
				return filepath.SkipDir
			}
			return dir(name)
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		switch {
		case info.Mode()&fs.ModeSymlink != 0:
			target, err := os.Readlink(p)
			if err != nil {
				return err
			}
			return tw.WriteHeader(&tar.Header{Typeflag: tar.TypeSymlink, Name: name, Linkname: target, Uid: r.uid, Gid: r.gid, ModTime: info.ModTime()})
		case !info.Mode().IsRegular():
			return nil // sockets, devices...: nothing an IaC run needs
		}
		hdr := &tar.Header{Typeflag: tar.TypeReg, Name: name, Size: info.Size(), Mode: int64(info.Mode().Perm() | 0o600), Uid: r.uid, Gid: r.gid, ModTime: info.ModTime()}
		if err := tw.WriteHeader(hdr); err != nil {
			return err
		}
		f, err := os.Open(p)
		if err != nil {
			return err
		}
		defer f.Close()
		_, err = io.Copy(tw, f)
		return err
	})
	if err != nil {
		return fmt.Errorf("docker runner: failed to pack the repository: %w", err)
	}
	return tw.Close()
}

type dockerSession struct {
	r    *DockerRunner
	id   string
	name string

	closeOnce sync.Once
}

func (s *dockerSession) Root() string { return repoDir }

// The image puts the engines on PATH under their own names.
func (s *dockerSession) Binary(name string) string { return name }

func (s *dockerSession) PlanPath(hostFile string) string {
	return path.Join(planDir, filepath.Base(hostFile))
}

func (s *dockerSession) Run(ctx context.Context, c Command, stdout, stderr io.Writer) error {
	limit := RunTimeout()
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()

	exec, err := s.r.cli.ContainerExecCreate(ctx, s.id, container.ExecOptions{
		Cmd:          append([]string{c.Binary}, c.Args...),
		Env:          append([]string{"HOME=" + homeDir, "CHECKPOINT_DISABLE=1"}, c.Env...),
		WorkingDir:   c.Dir,
		AttachStdout: true,
		AttachStderr: true,
	})
	if err != nil {
		return fmt.Errorf("docker runner: %w", err)
	}
	attached, err := s.r.cli.ContainerExecAttach(ctx, exec.ID, container.ExecAttachOptions{})
	if err != nil {
		return fmt.Errorf("docker runner: %w", err)
	}
	defer attached.Close()

	copied := make(chan error, 1)
	go func() {
		_, err := stdcopy.StdCopy(orDiscard(stdout), orDiscard(stderr), attached.Reader)
		copied <- err
	}()
	select {
	case err := <-copied:
		if err != nil && !errors.Is(err, io.EOF) {
			return fmt.Errorf("docker runner: reading the output: %w", err)
		}
	case <-ctx.Done():
		// A process inside a container can't be signalled on its own: the
		// whole session ends (the operation fails anyway).
		s.Close()
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return timeoutError(path.Base(c.Binary), limit)
		}
		return ctx.Err()
	}

	// The stream ends right before Docker records the exit code.
	for i := 0; i < 50; i++ {
		inspect, err := s.r.cli.ContainerExecInspect(context.Background(), exec.ID)
		if err != nil {
			return fmt.Errorf("docker runner: %w", err)
		}
		if !inspect.Running {
			if inspect.ExitCode != 0 {
				return &ExitError{Code: inspect.ExitCode, Reason: s.killedReason(inspect.ExitCode)}
			}
			return nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	return errors.New("docker runner: the command's exit status never arrived")
}

// killedReason explains a SIGKILL (exit 137): the kernel's OOM killer (the
// memory limit), or the sandbox stopped under the command.
func (s *dockerSession) killedReason(code int) string {
	if code != 137 {
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	c, err := s.r.cli.ContainerInspect(ctx, s.id)
	switch {
	case client.IsErrNotFound(err):
		return "the sandbox container was removed while the command ran"
	case err != nil:
		return "killed"
	case c.State != nil && c.State.OOMKilled:
		return fmt.Sprintf("out of memory: the sandbox is limited to %s (TOWERCRANE_RUNNER_MEMORY)", units.BytesSize(float64(s.r.cfg.Memory)))
	case c.State != nil && !c.State.Running:
		return "the sandbox container was stopped while the command ran"
	}
	return "killed (likely out of memory: TOWERCRANE_RUNNER_MEMORY)"
}

// Import copies a saved plan from the server into plan/.
func (s *dockerSession) Import(hostFile string) (string, error) {
	data, err := os.ReadFile(hostFile)
	if err != nil {
		return "", fmt.Errorf("saved plan not found (%v); run a new plan", err)
	}
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	name := filepath.Base(hostFile)
	if err := tw.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: name, Size: int64(len(data)), Mode: 0o600, Uid: s.r.uid, Gid: s.r.gid, ModTime: time.Now()}); err != nil {
		return "", err
	}
	if _, err := tw.Write(data); err != nil {
		return "", err
	}
	if err := tw.Close(); err != nil {
		return "", err
	}
	if err := s.r.cli.CopyToContainer(context.Background(), s.id, planDir, &buf, container.CopyToContainerOptions{}); err != nil {
		return "", fmt.Errorf("docker runner: failed to copy the plan into the container: %w", err)
	}
	return path.Join(planDir, name), nil
}

// Export copies a file the engines wrote (a saved plan) to the server,
// readable only by TowerCrane.
func (s *dockerSession) Export(sessionPath, hostFile string) error {
	rc, _, err := s.r.cli.CopyFromContainer(context.Background(), s.id, sessionPath)
	if err != nil {
		return fmt.Errorf("docker runner: failed to copy %s out of the container: %w", sessionPath, err)
	}
	defer rc.Close()
	tr := tar.NewReader(rc)
	for {
		hdr, err := tr.Next()
		if err != nil {
			return fmt.Errorf("docker runner: %s not in the copy from the container: %w", sessionPath, err)
		}
		if hdr.Typeflag != tar.TypeReg {
			continue
		}
		f, err := os.OpenFile(hostFile, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
		if err != nil {
			return err
		}
		if _, err := io.Copy(f, tr); err != nil {
			f.Close()
			return err
		}
		return f.Close()
	}
}

// maxReadFile bounds ReadFile: what it reads comes from code TowerCrane
// doesn't trust.
const maxReadFile = 1 << 20

// ReadFile reads a small file the engines wrote.
func (s *dockerSession) ReadFile(sessionPath string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	rc, _, err := s.r.cli.CopyFromContainer(ctx, s.id, sessionPath)
	if err != nil {
		if client.IsErrNotFound(err) {
			return nil, fs.ErrNotExist
		}
		return nil, fmt.Errorf("docker runner: failed to read %s: %w", sessionPath, err)
	}
	defer rc.Close()
	tr := tar.NewReader(rc)
	hdr, err := tr.Next()
	if err != nil {
		return nil, fmt.Errorf("docker runner: failed to read %s: %w", sessionPath, err)
	}
	if hdr.Typeflag != tar.TypeReg || hdr.Size > maxReadFile {
		return nil, fmt.Errorf("docker runner: %s is not a small regular file", sessionPath)
	}
	return io.ReadAll(tr)
}

// SyncBack copies files the engines left in the working directory back to
// the server's clone: local state (terraform.tfstate, its backup,
// terraform.tfstate.d/) and .terraform.lock.hcl. Without it, a project on
// local state would lose it with the container.
func (s *dockerSession) SyncBack(sessionDir, hostDir string, names []string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	for _, name := range names {
		rc, _, err := s.r.cli.CopyFromContainer(ctx, s.id, path.Join(sessionDir, name))
		if err != nil {
			if client.IsErrNotFound(err) {
				continue
			}
			return fmt.Errorf("docker runner: failed to copy %s back: %w", name, err)
		}
		err = extractTree(rc, hostDir)
		rc.Close()
		if err != nil {
			return fmt.Errorf("docker runner: failed to write %s back: %w", name, err)
		}
	}
	return nil
}

// extractTree writes a tar's directories and regular files under dest
// (private to TowerCrane). Anything else (links, devices) and any path
// leaving dest are refused: the archive comes from code TowerCrane doesn't
// trust.
func extractTree(r io.Reader, dest string) error {
	dest = filepath.Clean(dest)
	tr := tar.NewReader(r)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		target := filepath.Join(dest, filepath.FromSlash(hdr.Name))
		if target != dest && !strings.HasPrefix(target, dest+string(filepath.Separator)) {
			return fmt.Errorf("refusing %q: outside the working directory", hdr.Name)
		}
		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, 0o700); err != nil {
				return err
			}
		case tar.TypeReg:
			if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
				return err
			}
			f, err := os.OpenFile(target, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
			if err != nil {
				return err
			}
			if _, err := io.Copy(f, tr); err != nil {
				f.Close()
				return err
			}
			if err := f.Close(); err != nil {
				return err
			}
		default:
			return fmt.Errorf("refusing %q: not a regular file or directory", hdr.Name)
		}
	}
}

// Close removes the container and its volume (the copy of the repository,
// .terraform, the plan): nothing of the operation outlives it.
func (s *dockerSession) Close() error {
	var err error
	s.closeOnce.Do(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		err = s.r.cli.ContainerRemove(ctx, s.id, container.RemoveOptions{Force: true, RemoveVolumes: true})
		if err != nil {
			log.Printf("docker runner: failed to remove %s: %v (it is removed on the next start)", s.name, err)
		}
	})
	return err
}

// safeName keeps container names valid ([a-zA-Z0-9_.-]) and unique enough.
func safeName(id string) string {
	var b strings.Builder
	for _, r := range id {
		if r == '-' || r == '_' || r == '.' || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		}
	}
	if b.Len() == 0 {
		return strconv.FormatInt(time.Now().UnixNano(), 36)
	}
	return b.String()
}
