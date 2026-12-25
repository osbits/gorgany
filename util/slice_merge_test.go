package util

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// TestMergeSliceLeavesItsArgumentsAlone: it appended into the spare capacity of the first slice.
// MailService merges a mail's recipients with its cc and bcc, so two mails sent at once from
// one shared recipient list wrote over each other's, and one went to the other's bcc.
func TestMergeSliceLeavesItsArgumentsAlone(t *testing.T) {
	shared := make([]string, 1, 4)
	shared[0] = "team@example.com"

	first := MergeSlice(shared, nil, []string{"first@example.com"})
	second := MergeSlice(shared, nil, []string{"second@example.com"})

	assert.Equal(t, []string{"team@example.com", "first@example.com"}, first)
	assert.Equal(t, []string{"team@example.com", "second@example.com"}, second)
	assert.Equal(t, []string{"", "", ""}, shared[1:4], "nor is its spare capacity written to")
}
