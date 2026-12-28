package engine

import (
	"path"
	"strings"
)

// normalizeOwnsPattern converts a raw file/glob ownership pattern into a
// canonical slash-separated relative pattern:
//   - trims whitespace and converts backslashes to forward slashes
//   - strips leading "./" and "/"
//   - turns trailing "/" (directory prefix) into "/**"
//   - collapses "." and redundant slashes via path.Clean
//
// Empty strings and bare "." return "" and should be dropped by callers.
func normalizeOwnsPattern(raw string) string {
	p := strings.TrimSpace(raw)
	if p == "" {
		return ""
	}
	p = strings.ReplaceAll(p, `\`, "/")
	isDir := strings.HasSuffix(p, "/")
	for strings.HasPrefix(p, "./") {
		p = strings.TrimPrefix(p, "./")
	}
	p = strings.TrimLeft(p, "/")
	if p == "" {
		return ""
	}
	p = path.Clean(p)
	if p == "." || p == "" {
		return ""
	}
	if isDir && !strings.HasSuffix(p, "/**") && p != "**" {
		p += "/**"
	}
	return p
}

// normalizeOwns normalizes and deduplicates a slice of ownership patterns,
// preserving first-seen order.
func normalizeOwns(patterns []string) []string {
	if len(patterns) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(patterns))
	out := make([]string, 0, len(patterns))
	for _, raw := range patterns {
		n := normalizeOwnsPattern(raw)
		if n == "" || seen[n] {
			continue
		}
		seen[n] = true
		out = append(out, n)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// normalizeRelPath canonicalizes a workspace-relative file path for matching
// against ownership patterns.
func normalizeRelPath(raw string) string {
	p := strings.TrimSpace(raw)
	if p == "" {
		return ""
	}
	p = strings.ReplaceAll(p, `\`, "/")
	for strings.HasPrefix(p, "./") {
		p = strings.TrimPrefix(p, "./")
	}
	p = strings.TrimLeft(p, "/")
	if p == "" {
		return ""
	}
	p = path.Clean(p)
	if p == "." {
		return ""
	}
	return p
}

// matchesOwns reports whether relPath matches any of the ownership patterns.
// Patterns support exact paths, directory prefixes ("dir/" or "dir/**"),
// single-segment wildcards ("*", "?"), and cross-segment globs ("**").
func matchesOwns(relPath string, patterns []string) bool {
	p := normalizeRelPath(relPath)
	if p == "" {
		return false
	}
	pathSegs := strings.Split(p, "/")
	for _, raw := range patterns {
		pat := normalizeOwnsPattern(raw)
		if pat == "" {
			continue
		}
		if matchSegments(strings.Split(pat, "/"), pathSegs) {
			return true
		}
	}
	return false
}

// ownsOverlap reports whether any pattern in a can match the same file path as
// any pattern in b. When true, it returns the first overlapping normalized
// pattern pair (patA, patB).
func ownsOverlap(a, b []string) (string, string, bool) {
	na := normalizeOwns(a)
	nb := normalizeOwns(b)
	for _, pa := range na {
		sa := strings.Split(pa, "/")
		for _, pb := range nb {
			sb := strings.Split(pb, "/")
			if segmentsOverlap(sa, sb) {
				return pa, pb, true
			}
		}
	}
	return "", "", false
}

func matchSegments(pat, segs []string) bool {
	m, n := len(pat), len(segs)
	dp := make([][]bool, m+1)
	for i := range dp {
		dp[i] = make([]bool, n+1)
	}
	dp[m][n] = true
	for i := m - 1; i >= 0; i-- {
		if pat[i] == "**" {
			// "**" may match zero segments.
			dp[i][n] = dp[i+1][n]
			for j := n - 1; j >= 0; j-- {
				// Zero segments (dp[i+1][j]) or one+ segments (dp[i][j+1]).
				dp[i][j] = dp[i+1][j] || dp[i][j+1]
			}
			continue
		}
		for j := n - 1; j >= 0; j-- {
			if matchSegment(pat[i], segs[j]) && dp[i+1][j+1] {
				dp[i][j] = true
			}
		}
	}
	return dp[0][0]
}

// matchSegment matches a single path segment against a glob containing '*' and '?'.
func matchSegment(pat, s string) bool {
	pr, sr := []rune(pat), []rune(s)
	m, n := len(pr), len(sr)
	dp := make([][]bool, m+1)
	for i := range dp {
		dp[i] = make([]bool, n+1)
	}
	dp[m][n] = true
	for i := m - 1; i >= 0; i-- {
		if pr[i] == '*' {
			dp[i][n] = dp[i+1][n]
			for j := n - 1; j >= 0; j-- {
				dp[i][j] = dp[i+1][j] || dp[i][j+1]
			}
			continue
		}
		for j := n - 1; j >= 0; j-- {
			if (pr[i] == '?' || pr[i] == sr[j]) && dp[i+1][j+1] {
				dp[i][j] = true
			}
		}
	}
	return dp[0][0]
}

// segmentsOverlap reports whether two normalized slash-split glob patterns
// admit at least one common non-empty sequence of non-empty path segments.
func segmentsOverlap(a, b []string) bool {
	m, n := len(a), len(b)
	memo := make([][]int8, m+1)
	for i := range memo {
		memo[i] = make([]int8, n+1)
	}
	var solve func(i, j int) bool
	solve = func(i, j int) bool {
		if i == m && j == n {
			return true
		}
		if memo[i][j] != 0 {
			return memo[i][j] == 1
		}
		ok := false
		switch {
		case i < m && a[i] == "**" && j < n && b[j] == "**":
			ok = solve(i+1, j) || solve(i, j+1)
		case i < m && a[i] == "**":
			ok = solve(i+1, j) || (j < n && solve(i, j+1))
		case j < n && b[j] == "**":
			ok = solve(i, j+1) || (i < m && solve(i+1, j))
		case i < m && j < n:
			ok = segmentPatternsOverlap(a[i], b[j]) && solve(i+1, j+1)
		}
		if ok {
			memo[i][j] = 1
		} else {
			memo[i][j] = -1
		}
		return ok
	}
	return solve(0, 0)
}

// segmentPatternsOverlap reports whether two single-segment glob patterns
// ('*' and '?' only) can match a common non-empty segment string.
func segmentPatternsOverlap(a, b string) bool {
	ar, br := []rune(a), []rune(b)
	m, n := len(ar), len(br)
	var memo [2][][]int8
	for k := range memo {
		memo[k] = make([][]int8, m+1)
		for i := range memo[k] {
			memo[k][i] = make([]int8, n+1)
		}
	}
	var solve func(i, j int, nonEmpty int) bool
	solve = func(i, j int, nonEmpty int) bool {
		if i == m && j == n {
			return nonEmpty == 1
		}
		if memo[nonEmpty][i][j] != 0 {
			return memo[nonEmpty][i][j] == 1
		}
		ok := false
		switch {
		case i < m && ar[i] == '*' && j < n && br[j] == '*':
			ok = solve(i+1, j, nonEmpty) || solve(i, j+1, nonEmpty) || solve(i+1, j+1, 1)
		case i < m && ar[i] == '*':
			ok = solve(i+1, j, nonEmpty) || (j < n && solve(i, j+1, 1))
		case j < n && br[j] == '*':
			ok = solve(i, j+1, nonEmpty) || (i < m && solve(i+1, j, 1))
		case i < m && j < n:
			if ar[i] == '?' || br[j] == '?' || ar[i] == br[j] {
				ok = solve(i+1, j+1, 1)
			}
		}
		if ok {
			memo[nonEmpty][i][j] = 1
		} else {
			memo[nonEmpty][i][j] = -1
		}
		return ok
	}
	return solve(0, 0, 0)
}
