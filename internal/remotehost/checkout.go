package remotehost

import (
	"errors"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"drawa/internal/procx"
)

var (
	commitID = regexp.MustCompile(`^(?:[0-9a-f]{40}|[0-9a-f]{64})$`)
	repoHost = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]*(?::[0-9]+)?$`)
	repoPart = regexp.MustCompile(`^[a-zA-Z0-9._~+-]+$`)
	sshAlias = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`) // no leading "-": it would read as an ssh flag
)

// ReadCheckout identifies the repo a folder belongs to (itself or the checkout it sits in, top) for a handoff.
// Uncommitted tracked changes don't block a handoff (the host carries on without them); dirty reports them so
// the caller can warn. An error means there's no repo to hand over, and the host works in its own folder.
func ReadCheckout(root string) (repo, commit, top string, dirty bool, err error) {
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		return "", "", "", false, errors.New("could not resolve the checkout path")
	}
	root, err = filepath.Abs(root)
	if err != nil {
		return "", "", "", false, errors.New("could not read the checkout path")
	}
	git := func(args ...string) (string, bool) {
		argv := append([]string{"git", "--no-optional-locks"}, args...)
		result, err := procx.RunEnvIn(root, 5*time.Second, "", nil, argv...)
		if err != nil || result.Code != 0 {
			return "", false
		}
		return strings.TrimSpace(result.Stdout), true
	}
	top, ok := git("rev-parse", "--show-toplevel")
	if !ok {
		return "", "", "", false, errors.New("this folder isn't in a Git checkout")
	}
	origin, _ := git("config", "--get", "remote.origin.url")
	repo = originIdentity(origin)
	if repo == "" {
		return "", "", "", false, errors.New("this checkout has no supported Git origin")
	}
	commit, ok = git("rev-parse", "--verify", "HEAD^{commit}")
	if !ok || !commitID.MatchString(commit) {
		return "", "", "", false, errors.New("this checkout has no commit yet")
	}
	status, ok := git("status", "--porcelain=v1", "--untracked-files=no", "--ignore-submodules=untracked")
	if !ok {
		return "", "", "", false, errors.New("could not check the tracked working tree")
	}
	return repo, commit, top, status != "", nil
}

func originIdentity(origin string) string {
	var host, path string
	if strings.Contains(origin, "://") {
		u, err := url.Parse(origin)
		if err != nil {
			return ""
		}
		switch u.Scheme {
		case "https", "http", "ssh", "git":
		default:
			return ""
		}
		host, path = u.Hostname(), u.Path
		if u.Scheme == "ssh" {
			host = sshHostname(host)
		}
		port := u.Port()
		defaultPorts := map[string]string{"https": "443", "http": "80", "ssh": "22", "git": "9418"}
		if port != "" && port != defaultPorts[u.Scheme] {
			host += ":" + port
		}
	} else {
		var ok bool
		host, path, ok = strings.Cut(origin, ":")
		if !ok {
			return ""
		}
		if _, hostname, found := strings.Cut(host, "@"); found {
			host = hostname
		}
		host = sshHostname(host)
	}
	host = strings.ToLower(host)
	path = strings.TrimSuffix(strings.Trim(path, "/"), ".git")
	if host == "github.com" {
		path = strings.ToLower(path)
	}
	repo := host + "/" + path
	if !validRepo(repo) {
		return ""
	}
	return repo
}

// sshHostname turns an ~/.ssh/config Host alias (git@gh_work:org/repo) into its real hostname, so a laptop
// with an alias and a host cloned over HTTPS name the same repo alike. ssh -G only reads config, never
// connects. A variable so tests can stub it.
var sshHostname = func(alias string) string {
	if !sshAlias.MatchString(alias) {
		return alias
	}
	result, err := procx.RunEnvIn("", 5*time.Second, "", nil, "ssh", "-G", alias)
	if err != nil || result.Code != 0 {
		return alias
	}
	for _, line := range strings.Split(result.Stdout, "\n") {
		if name, found := strings.CutPrefix(line, "hostname "); found && strings.TrimSpace(name) != "" {
			return strings.TrimSpace(name)
		}
	}
	return alias
}

func validRepo(repo string) bool {
	host, path, ok := strings.Cut(repo, "/")
	if !ok || len(repo) > 512 || !repoHost.MatchString(host) {
		return false
	}
	for _, part := range strings.Split(path, "/") {
		if part == "." || part == ".." || !repoPart.MatchString(part) {
			return false
		}
	}
	return strings.Contains(path, "/")
}
