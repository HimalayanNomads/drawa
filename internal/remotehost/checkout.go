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
)

// ReadCheckout identifies a committed checkout that can be handed to a remote host.
func ReadCheckout(root string) (repo, commit string, err error) {
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		return "", "", errors.New("could not resolve the checkout path")
	}
	root, err = filepath.Abs(root)
	if err != nil {
		return "", "", errors.New("could not read the checkout path")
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
	if !ok || top != root {
		return "", "", errors.New("open the Git checkout root to continue on a host")
	}
	origin, _ := git("config", "--get", "remote.origin.url")
	repo = originIdentity(origin)
	if repo == "" {
		return "", "", errors.New("the checkout needs a supported Git origin")
	}
	commit, ok = git("rev-parse", "--verify", "HEAD^{commit}")
	if !ok || !commitID.MatchString(commit) {
		return "", "", errors.New("the checkout has no current commit")
	}
	status, ok := git("status", "--porcelain=v1", "--untracked-files=no", "--ignore-submodules=untracked")
	if !ok {
		return "", "", errors.New("could not check the tracked working tree")
	}
	if status != "" {
		return "", "", errors.New("commit or set aside the tracked changes before continuing on a host")
	}
	return repo, commit, nil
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
