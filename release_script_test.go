package gorgany

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// TestTheReleaseScriptLeavesDevelopOnThePublishedCommit runs push.sh with a docker that publishes nothing, and
// a directory in place of GitHub. The host has no key for GitHub over SSH.
func TestTheReleaseScriptLeavesDevelopOnThePublishedCommit(t *testing.T) {
	for _, name := range []string{"bash", "git"} {
		if _, err := exec.LookPath(name); err != nil {
			t.Skipf("needs %s", name)
		}
	}
	home := t.TempDir()
	repository, published := filepath.Join(home, "repository"), filepath.Join(home, "github", "osbits", "gorgany.git")
	// Without git's own variables: in a hook or a rebase they name the repository of the developer.
	environment := slices.DeleteFunc(os.Environ(), func(variable string) bool {
		return strings.HasPrefix(variable, "GIT_")
	})
	environment = append(environment,
		"PATH="+home+string(os.PathListSeparator)+os.Getenv("PATH"),
		"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+filepath.Join(home, "gitconfig"), "GIT_SSH_COMMAND=false",
		"ID_OSBITS_KEY_PATH="+filepath.Join(home, "key"))
	run := func(name string, arguments ...string) (string, error) {
		command := exec.Command(name, arguments...)
		command.Dir, command.Env = repository, environment
		output, err := command.CombinedOutput()
		return strings.TrimSpace(string(output)), err
	}
	git := func(arguments ...string) string {
		t.Helper()
		output, err := run("git", arguments...)
		if err != nil {
			t.Fatalf("git %v: %v\n%s", arguments, err, output)
		}
		return output
	}
	write := func(path, content string, mode os.FileMode) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), mode); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(home, "docker"), "#!/bin/sh\nexit 0\n", 0o700)
	write(filepath.Join(home, "key"), "not a key", 0o600)
	write(filepath.Join(home, "gitconfig"), "[user]\n\tname = t\n\temail = t@example.com\n"+
		"[url \""+filepath.Join(home, "github")+"/\"]\n\tinsteadOf = https://github.com/\n", 0o600)
	for _, name := range []string{"push.sh", "index-lock.sh"} {
		content, err := os.ReadFile(filepath.Join(".github", name))
		if err != nil {
			t.Fatal(err)
		}
		write(filepath.Join(repository, ".github", name), string(content), 0o700)
	}
	git("init", "--quiet", "--initial-branch=develop")
	git("add", ".")
	git("commit", "--quiet", "--message=before")
	git("remote", "add", "github", "git@github.com:osbits/gorgany.git")

	before := git("rev-parse", "develop")
	output, err := run("bash", ".github/push.sh", "v0.0.1")
	if err == nil || !strings.Contains(output, "The release is published, but develop could not be fetched") {
		t.Fatalf("without GitHub: %v\n%s", err, output)
	}
	if branches := git("branch", "--format=%(refname:short)"); branches != "develop" {
		t.Fatalf("without GitHub the branches are to stay as they were, and are %q", branches)
	}

	git("clone", "--quiet", "--bare", repository, published)
	git("commit", "--quiet", "--allow-empty", "--message=published")
	git("push", "--quiet", published, "develop")
	after := git("rev-parse", "develop")
	git("reset", "--quiet", "--hard", before)
	if output, err = run("bash", ".github/push.sh", "v0.0.1"); err != nil {
		t.Fatalf("%v\n%s", err, output)
	}
	if got := git("rev-parse", "HEAD", "develop", "github/develop"); got != strings.Join([]string{after, after, after}, "\n") {
		t.Errorf("HEAD, develop and github/develop are\n%s\nand not at %s", got, after)
	}
	if upstream := git("rev-parse", "--abbrev-ref", "develop@{upstream}"); upstream != "github/develop" {
		t.Errorf("develop follows %q", upstream)
	}
	if branches := git("branch", "--format=%(refname:short) %(objectname)"); !regexp.MustCompile(
		`(?m)^develop-\d{10} ` + before + `$`).MatchString(branches) {
		t.Errorf("the develop from before is not archived:\n%s", branches)
	}
}
