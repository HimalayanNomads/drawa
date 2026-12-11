package remotehost

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"drawa/internal/procx"
)

// folderName is a single, plain path element: the local checkout's folder name, used as a tie-break and as the
// name of a fresh clone.
var folderName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)

// cloneURL turns a normalized origin (github.com/acme/project) into what git clones. A variable so tests can
// point it at a local repo.
var cloneURL = func(repo string) string { return "https://" + repo + ".git" }

// checkoutFor finds the checkout of req.Repo under the host folder: the folder itself, or a repo up to two
// levels below it, preferring one named like the local checkout. With none, it clones one in. Like a server,
// the host takes any repo it can reach rather than one fixed project.
func (h *Host) checkoutFor(req Request) (dir string, cloned bool, err error) {
	var matches []string
	for _, candidate := range repoFolders(h.root) {
		if repo, _, _, err := ReadCheckout(candidate); err == nil && repo == req.Repo {
			matches = append(matches, candidate)
		}
	}
	for _, match := range matches {
		if filepath.Base(match) == req.Folder {
			return match, false, nil
		}
	}
	if len(matches) > 0 {
		return matches[0], false, nil
	}
	name := req.Folder
	if name == "" {
		name = filepath.Base(req.Repo)
	}
	dir = filepath.Join(h.root, name)
	if _, err := os.Stat(dir); err == nil {
		return "", false, fmt.Errorf("%s already exists and is a different repository", dir)
	}
	if err := clone(cloneURL(req.Repo), "https://"+req.Repo+".git", dir); err != nil {
		os.RemoveAll(dir)
		return "", false, err
	}
	return dir, true, nil
}

// repoFolders lists root and the folders up to two levels below it that hold a .git, skipping dot folders and
// node_modules.
func repoFolders(root string) []string {
	var found []string
	var walk func(dir string, depth int)
	walk = func(dir string, depth int) {
		if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
			found = append(found, dir)
			return // a repo's own subfolders are its business
		}
		if depth == 2 {
			return
		}
		entries, _ := os.ReadDir(dir)
		for _, entry := range entries {
			if entry.IsDir() && !strings.HasPrefix(entry.Name(), ".") && entry.Name() != "node_modules" {
				walk(filepath.Join(dir, entry.Name()), depth+1)
			}
		}
	}
	walk(root, 0)
	return found
}

// clone uses gh's stored login for HTTPS when gh is installed, and keeps it on that one repo only, so the host
// can fetch private repos later without a global credential helper. The clone's origin is set to origin, the
// canonical URL, so the next run finds it by the same identity.
func clone(url, origin, dir string) error {
	argv := []string{"git", "clone", "--quiet", url, dir}
	helper := ""
	if gh, err := exec.LookPath("gh"); err == nil {
		helper = "!" + gh + " auth git-credential"
		argv = []string{"git", "-c", "credential.helper=", "-c", "credential.helper=" + helper, "clone", "--quiet", url, dir}
	}
	result, err := procx.RunEnvIn("", 10*time.Minute, "", []string{"GIT_TERMINAL_PROMPT=0"}, argv...)
	if err != nil || result.Code != 0 {
		return errors.New("could not clone the repository on the host") // no URL: run messages keep repos private
	}
	procx.RunEnvIn(dir, 5*time.Second, "", nil, "git", "remote", "set-url", "origin", origin)
	if helper != "" {
		procx.RunEnvIn(dir, 5*time.Second, "", nil, "git", "config", "credential.helper", helper)
	}
	return nil
}

// checkoutNote tells the agent (and you) how the host's checkout differs from where the session left off.
func checkoutNote(dir string, cloned bool, want, have string, dirty bool) string {
	var parts []string
	if cloned {
		parts = append(parts, "The host cloned this repository into "+dir+" for this run.")
	}
	if want != have {
		parts = append(parts, fmt.Sprintf("The session was on commit %s; this checkout is on %s.", short(want), short(have)))
	}
	if dirty {
		parts = append(parts, "This checkout has uncommitted changes from earlier work.")
	}
	if len(parts) == 0 {
		return ""
	}
	return strings.Join(parts, " ") + " Your local uncommitted changes, if any, are not here."
}

func short(commit string) string {
	if len(commit) > 12 {
		return commit[:12]
	}
	return commit
}
