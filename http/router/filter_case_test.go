package router

import (
	"testing"

	grghttp "github.com/osbits/gorgany/v2/http"
	"github.com/stretchr/testify/assert"
)

// TestAFilterRunsInAnyCase: where the file system ignores case, /public/Invoices/7.txt is the
// invoice a filter on /public/invoices/** guards, and it was served without asking.
func TestAFilterRunsInAnyCase(t *testing.T) {
	filter := grghttp.NewMiddlewareConfigBuilder().AsFilter().
		WithPattern("/public/invoices/**").WithExcludePatterns([]string{"/public/invoices/terms/**"}).Build()
	for path, want := range map[string]bool{
		"/public/invoices/7.txt":        true,
		"/public/Invoices/7.txt":        true,
		"/public/INVOICES":              true,
		"/public//x/../Invoices/7.txt":  true,
		"/public/invoices/terms/a.txt":  false,
		"/public/invoices/Terms/a.txt":  true, // only the path it names switches a filter off
		"/public/images/invoices/a.txt": false,
	} {
		assert.Equal(t, want, filterApplies(filter, path), path)
	}
}
