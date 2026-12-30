package store

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path"
	"strings"
	"unicode"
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
	fail := func(code, message string) {
		result.OK = false
		result.Diagnostics = append(result.Diagnostics, validationDiagnostic(code, "error", message))
	}
	temp, err := os.MkdirTemp("", "beech-validate-")
	if err != nil {
		fail("STAGING_FAILED", "Cannot create temporary staging.")
		return result
	}
	defer func() {
		if removeAll(temp) != nil {
			fail("CLEANUP_FAILED", "Cannot remove temporary staging.")
		}
	}()

	scratch := Store{dir: temp}
	others := &remotes{added: true}
	candidate, err := scratch.fetchCandidate(ctx, address, ref, others, func(proposal string) (string, error) {
		return proposal, nil
	})
	if errors.Is(err, errSourceScan) {
		fail("SCAN_REFUSED", "The source scanner could not approve the staged content.")
		return result
	}
	if err != nil {
		fail("SOURCE_INVALID", "Beech could not stage or parse the source.")
		return result
	}
	// The outer cleanup also handles errors after candidate creation.
	result.OK = true
	for _, pkg := range candidate.Snapshot.Marketplace.Packages {
		if pkg.Unavailable != "" || pkg.NotChosen {
			fail("PACKAGE_UNAVAILABLE", "A package could not be validated.")
			continue
		}
		for _, item := range pkg.Items {
			if item.Broken != "" {
				result.OK = false
				found := validationDiagnostic("ITEM_INVALID", "error", "Beech could not read this package item.")
				found.Location = sourceLocation(pkg.Dir, item.File)
				result.Diagnostics = append(result.Diagnostics, found)
			}
		}
	}
	if len(others.failedBundles) != 0 {
		fail("BUNDLE_UNAVAILABLE", "A package bundle could not be validated.")
	}
	if len(candidate.Snapshot.ScanWarnings) > 0 {
		result.Diagnostics = append(result.Diagnostics, validationDiagnostic(
			"SCAN_WARNING", "warning", "The source scanner reported findings or limited coverage."))
	}
	return result
}
