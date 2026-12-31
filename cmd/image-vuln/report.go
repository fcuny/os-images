// SPDX-License-Identifier: LGPL-2.1-or-later

package main

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"text/tabwriter"
)

// finding is a vulnerability of a package. where is the program that has the package in it, or Debian's source
// package.
type finding struct {
	where, pkg, installed, id, severity, fixed string
}

// severities are grype's, worst first. The last one is also for a severity that isn't here.
var severities = []string{"Critical", "High", "Medium", "Low", "Negligible", "Unknown"}

func rank(severity string) int {
	if i := slices.Index(severities, severity); i >= 0 {
		return i
	}
	return len(severities) - 1
}

// findingsOf are the vulnerabilities in what grype says about an SBOM, each one once. grype leaves out the files that
// the SBOM has for a package, but keeps the package's ID.
func findingsOf(matches, sbom []byte) ([]finding, error) {
	files, err := filesOf(sbom)
	if err != nil {
		return nil, err
	}
	var scan struct {
		Matches []struct {
			Vulnerability struct {
				ID       string `json:"id"`
				Severity string `json:"severity"`
				Fix      struct {
					State    string   `json:"state"`
					Versions []string `json:"versions"`
				} `json:"fix"`
			} `json:"vulnerability"`
			Artifact struct {
				ID        string `json:"id"`
				Name      string `json:"name"`
				Version   string `json:"version"`
				Type      string `json:"type"`
				Upstreams []struct {
					Name string `json:"name"`
				} `json:"upstreams"`
			} `json:"artifact"`
		} `json:"matches"`
	}
	if err := json.Unmarshal(matches, &scan); err != nil {
		return nil, fmt.Errorf("reading grype's report: %w", err)
	}
	if scan.Matches == nil {
		return nil, errors.New("grype's report has no list of matches")
	}

	var findings []finding
	seen := map[finding]bool{}
	for _, match := range scan.Matches {
		pkg, vulnerability := match.Artifact, match.Vulnerability
		f := finding{pkg: pkg.Name, installed: pkg.Version, id: vulnerability.ID, severity: vulnerability.Severity}
		if vulnerability.Fix.State == "fixed" {
			// A fix without a version is still one.
			f.fixed = cmp.Or(strings.Join(vulnerability.Fix.Versions, ", "), "a newer version")
		}
		if pkg.Type == "deb" {
			// Debian fixes a source package, such as glibc, and with it all the packages it makes.
			if len(pkg.Upstreams) > 0 {
				f.pkg = pkg.Upstreams[0].Name
			}
			f.where = f.pkg + " (Debian)"
		} else {
			paths := files["SPDXRef-"+pkg.ID]
			if len(paths) == 0 {
				return nil, fmt.Errorf("the SBOM doesn't say which file has %s %s (%s)", pkg.Name, pkg.Version, pkg.ID)
			}
			f.where = strings.Join(paths, ", ")
		}
		if !seen[f] {
			seen[f] = true
			findings = append(findings, f)
		}
	}
	return findings, nil
}

// filesOf are the files of each package in an SBOM, by the package's ID.
func filesOf(sbom []byte) (map[string][]string, error) {
	var document struct {
		Files []struct {
			ID   string `json:"SPDXID"`
			Name string `json:"fileName"`
		} `json:"files"`
		Relationships []struct {
			From string `json:"spdxElementId"`
			To   string `json:"relatedSpdxElement"`
		} `json:"relationships"`
	}
	if err := json.Unmarshal(sbom, &document); err != nil {
		return nil, fmt.Errorf("reading the SBOM: %w", err)
	}
	names := map[string]string{}
	for _, file := range document.Files {
		names[file.ID] = "/" + strings.TrimPrefix(file.Name, "/")
	}
	files := map[string][]string{}
	for _, r := range document.Relationships {
		if name, ok := names[r.To]; ok && !slices.Contains(files[r.From], name) {
			files[r.From] = append(files[r.From], name)
		}
	}
	return files, nil
}

// group is what one program, or one source package, has.
type group struct {
	where    string
	findings []finding
	counts   [6]int // For each of severities.
}

// report writes the findings that have a fix, or all of them: how many each program has, then what they are. The
// worst come first.
func report(w io.Writer, findings []finding, all bool) error {
	groups, hidden := groupsOf(findings, all)
	out := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	if len(groups) == 0 {
		fmt.Fprintln(out, "Nothing to fix.")
	} else {
		fmt.Fprintf(out, "WHERE\t%s\n", strings.ToUpper(strings.Join(severities, "\t")))
	}
	for _, g := range groups {
		fmt.Fprint(out, g.where)
		for _, n := range g.counts {
			fmt.Fprintf(out, "\t%d", n)
		}
		fmt.Fprintln(out)
	}
	for _, g := range groups {
		// Flush ends the columns of what comes before.
		out.Flush()
		fmt.Fprintf(out, "\n%s\n", g.where)
		for _, f := range g.findings {
			fix := "no fix"
			if f.fixed != "" {
				fix = "fixed in " + f.fixed
			}
			fmt.Fprintf(out, "  %s\t%s\t%s\t%s\t%s\n", f.severity, f.id, f.pkg, f.installed, fix)
		}
	}
	if hidden > 0 {
		fmt.Fprintf(out, "\n%d more have no fix. -all lists them.\n", hidden)
	}
	return out.Flush()
}

func groupsOf(findings []finding, all bool) (groups []*group, hidden int) {
	byWhere := map[string]*group{}
	for _, f := range findings {
		if f.fixed == "" && !all {
			hidden++
			continue
		}
		g := byWhere[f.where]
		if g == nil {
			g = &group{where: f.where}
			byWhere[f.where] = g
			groups = append(groups, g)
		}
		g.findings = append(g.findings, f)
		g.counts[rank(f.severity)]++
	}
	slices.SortFunc(groups, func(a, b *group) int {
		return cmp.Or(slices.Compare(b.counts[:], a.counts[:]), strings.Compare(a.where, b.where))
	})
	for _, g := range groups {
		slices.SortFunc(g.findings, func(a, b finding) int {
			return cmp.Or(cmp.Compare(rank(a.severity), rank(b.severity)), strings.Compare(a.id, b.id),
				strings.Compare(a.pkg, b.pkg), strings.Compare(a.installed, b.installed))
		})
	}
	return groups, hidden
}
