package store

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path"
	"strings"
	"unicode"

	"github.com/valksor/beech/internal/pkgformat"
)

// ValidationDiagnostic contains only fixed text and a source-relative location.
type ValidationDiagnostic struct {
	Code     string `json:"code"`
	Severity string `json:"severity"`
	Location string `json:"location"`
	Message  string `json:"message"`
}

// ValidationResult is the safe output of a source validation.
type ValidationResult struct {
	OK          bool                   `json:"ok"`
	Diagnostics []ValidationDiagnostic `json:"diagnostics"`
}

func validationDiagnostic(code, severity, message string) ValidationDiagnostic {
	return ValidationDiagnostic{Code: code, Severity: severity, Location: ".", Message: message}
}

func (r *ValidationResult) fail(code, message string) {
	r.OK = false
	r.Diagnostics = append(r.Diagnostics, validationDiagnostic(code, "error", message))
}

func sourceLocation(folder, file string) string {
	if file == "" || !fs.ValidPath(file) || (folder != "" && !fs.ValidPath(folder)) ||
		strings.ContainsFunc(folder+file, unicode.IsControl) {
		return "."
	}
	return path.Join(folder, file)
}

// ValidateSource stages and scans a source without reading or changing the live store.
// A location of "." denotes the source root, not a particular file.
func ValidateSource(ctx context.Context, address, ref string) (result ValidationResult) {
	result.Diagnostics = []ValidationDiagnostic{}
	temp, err := os.MkdirTemp("", "beech-validate-")
	if err != nil {
		result.fail("STAGING_FAILED", "Cannot create temporary staging.")
		return result
	}
	defer func() {
		if removeAll(temp) != nil {
			result.fail("CLEANUP_FAILED", "Cannot remove temporary staging.")
		}
	}()

	scratch := Store{dir: temp}
	others := &remotes{added: true}
	candidate, err := scratch.fetchCandidate(ctx, address, ref, others, func(proposal string) (string, error) {
		return proposal, nil
	})
	if errors.Is(err, errSourceScan) {
		result.fail("SCAN_REFUSED", "The source scanner could not approve the staged content.")
		return result
	}
	if err != nil {
		result.fail("SOURCE_INVALID", "Beech could not stage or parse the source.")
		return result
	}
	return describeValidation(result, candidate)
}

func describeValidation(result ValidationResult, candidate *Candidate) ValidationResult {
	result.OK = true
	checkComponents := func(folder string, components []pkgformat.Component) {
		for _, component := range components {
			if component.Kind == "broken-file" {
				result.OK = false
				found := validationDiagnostic("COMPONENT_INVALID", "error", "Beech could not read this source declaration.")
				found.Location = sourceLocation(folder, component.File)
				result.Diagnostics = append(result.Diagnostics, found)
			}
		}
	}
	checkComponents("", candidate.Snapshot.Marketplace.Unsupported)
	for _, pkg := range candidate.Snapshot.Marketplace.Packages {
		if pkg.Unavailable != "" || pkg.NotChosen {
			result.fail("PACKAGE_UNAVAILABLE", "A package could not be validated.")
			continue
		}
		checkComponents(pkg.Dir, pkg.Components)
		for _, item := range pkg.Items {
			if item.Broken != "" {
				result.OK = false
				found := validationDiagnostic("ITEM_INVALID", "error", "Beech could not read this package item.")
				found.Location = sourceLocation(pkg.Dir, item.File)
				result.Diagnostics = append(result.Diagnostics, found)
			}
		}
	}
	if len(candidate.others.failedBundles) != 0 {
		result.fail("BUNDLE_UNAVAILABLE", "A package bundle could not be validated.")
	}
	if len(candidate.Snapshot.ScanWarnings) > 0 {
		result.Diagnostics = append(result.Diagnostics, validationDiagnostic(
			"SCAN_WARNING", "warning", "The source scanner reported findings or limited coverage."))
	}
	return result
}
