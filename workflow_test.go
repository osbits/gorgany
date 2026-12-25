package gorgany

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// TestEveryWorkflowActionIsPinnedToACommit: a tag such as v4 can be moved to other code, which would
// then run in this repository's workflows. The comment behind the commit names its version, and is
// what Dependabot reads.
func TestEveryWorkflowActionIsPinnedToACommit(t *testing.T) {
	workflows, err := filepath.Glob(".github/workflows/*.y*ml")
	if err != nil || len(workflows) == 0 {
		t.Fatalf("no workflow found: %v", err)
	}
	uses := regexp.MustCompile(`^\s*(?:- )?uses:\s*(\S.*)$`)
	pinned := regexp.MustCompile(`^[\w./-]+@[0-9a-f]{40} # v\d+\.\d+\.\d+$`)
	seen := 0
	for _, workflow := range workflows {
		content, err := os.ReadFile(workflow)
		if err != nil {
			t.Fatal(err)
		}
		for i, line := range strings.Split(string(content), "\n") {
			if action := uses.FindStringSubmatch(line); action != nil {
				seen++
				if !pinned.MatchString(action[1]) {
					t.Errorf("%s:%d: %s is not pinned to a commit with its version in a comment", workflow, i+1, action[1])
				}
			}
		}
	}
	if seen == 0 {
		t.Error("no action was found, so nothing was checked")
	}
}
