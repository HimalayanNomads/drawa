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
		if repo, _, _, _, err := ReadCheckout(candidate); err == nil && repo == req.Repo {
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

// ghHelper is gh's git credential helper when gh is installed, so the host clones and fetches private repos with
// gh's stored login without a global credential helper.
func ghHelper() string {
	if gh, err := exec.LookPath("gh"); err == nil {
		return "!" + gh + " auth git-credential"
	}
	return ""
}

// gitNet runs a git command that may reach the network: no prompts, gh's login when there is one.
func gitNet(dir string, timeout time.Duration, args ...string) bool {
	argv := []string{"git"}
	if helper := ghHelper(); helper != "" {
		argv = append(argv, "-c", "credential.helper=", "-c", "credential.helper="+helper)
	}
	// procx replaces the environment when given one: keep ours, or gh can't find its login without HOME
	env := append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	result, err := procx.RunEnvIn(dir, timeout, "", env, append(argv, args...)...)
	return err == nil && result.Code == 0
}

// git runs a local git command in dir and returns its trimmed output.
func git(dir string, args ...string) (string, bool) {
	result, err := procx.RunEnvIn(dir, 30*time.Second, "", nil, append([]string{"git"}, args...)...)
	if err != nil || result.Code != 0 {
		return "", false
	}
	return strings.TrimSpace(result.Stdout), true
}

// clone keeps gh's login on the new repo only, so later fetches work too. Its origin is set to origin, the
// canonical URL, so the next run finds it by the same identity.
func clone(url, origin, dir string) error {
	helper := ghHelper()
	if !gitNet("", 10*time.Minute, "clone", "--quiet", url, dir) {
		return errors.New("could not clone the repository on the host") // no URL: run messages keep repos private
	}
	procx.RunEnvIn(dir, 5*time.Second, "", nil, "git", "remote", "set-url", "origin", origin)
	if helper != "" {
		procx.RunEnvIn(dir, 5*time.Second, "", nil, "git", "config", "credential.helper", helper)
	}
	return nil
}

// workspaceFor gives the run its own git worktree of checkout at the session's commit, so the host's checkout
// (another branch, its own edits) is never touched and never in the way. One worktree per card, under
// <host folder>/.drawa-worktrees, reused by the card's later runs so the work carries on where it stopped.
func (h *Host) workspaceFor(req Request, checkout string, cloned bool) (dir, note string, err error) {
	var notes []string
	if cloned {
		notes = append(notes, "The host cloned this repository into "+checkout+" for this session.")
	}
	name := req.Folder
	if name == "" {
		name = filepath.Base(checkout)
	}
	dir = filepath.Join(h.root, ".drawa-worktrees", name+"-"+req.CardID)
	if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
		notes = append(notes, "This worktree ("+dir+") holds the earlier host runs of this session.")
		return dir, strings.Join(notes, " "), nil
	}
	base := req.Commit
	if _, ok := git(checkout, "cat-file", "-e", base+"^{commit}"); !ok {
		gitNet(checkout, 2*time.Minute, "fetch", "--quiet", "origin", base)
	}
	if _, ok := git(checkout, "cat-file", "-e", base+"^{commit}"); !ok {
		// an unpushed commit: start from the newest the host has, and say so
		if base, ok = git(checkout, "rev-parse", "--verify", "origin/HEAD^{commit}"); !ok {
			base, _ = git(checkout, "rev-parse", "--verify", "HEAD^{commit}")
		}
		notes = append(notes, fmt.Sprintf("The session's commit %s isn't on the host (push it to share it); this worktree starts from %s.", short(req.Commit), short(base)))
	}
	if err := os.MkdirAll(filepath.Dir(dir), 0755); err != nil {
		return "", "", err
	}
	if _, ok := git(checkout, "worktree", "add", "--quiet", "--detach", dir, base); !ok {
		return "", "", errors.New("could not create a worktree for this session")
	}
	notes = append(notes, "This run works in its own worktree, "+dir+".")
	return dir, strings.Join(notes, " ") + " Your local uncommitted changes, if any, are not here.", nil
}

func short(commit string) string {
	if len(commit) > 12 {
		return commit[:12]
	}
	return commit
}
