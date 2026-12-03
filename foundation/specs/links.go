package specs

import (
	"bufio"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

var (
	inlineLink    = regexp.MustCompile(`\]\(\s*<?([^)\s>]+)>?(?:\s+"[^"]*")?\s*\)`)
	referenceLink = regexp.MustCompile(`^\s{0,3}\[[^\]]+\]:\s*<?([^\s>]+)>?`)
	inlineCode    = regexp.MustCompile("`[^`]*`")
	hasScheme     = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9+.-]*:`)
)

// CheckDocLinks reports each relative link, inline or a reference
// definition, in the Markdown files under dir, relative to root, whose
// file doesn't exist. A link with a scheme, a fragment alone, or one in
// code is left alone, and so is a link's fragment: only the file is
// checked. A link starting with / is relative to root.
func CheckDocLinks(root, dir string) error {
	paths, err := files(filepath.Join(root, dir), ".md")
	if err != nil {
		return err
	}
	var found []string
	for _, path := range paths {
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 0, 64*1024), 1<<20)
		fence, n := "", 0
		for sc.Scan() {
			n++
			line := sc.Text()
			if trimmed := strings.TrimLeft(line, " "); strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
				switch {
				case fence == "":
					fence = trimmed[:3]
				case strings.HasPrefix(trimmed, fence):
					fence = ""
				}
				continue
			}
			if fence != "" {
				continue
			}
			line = inlineCode.ReplaceAllString(line, "")
			var targets []string
			for _, m := range inlineLink.FindAllStringSubmatch(line, -1) {
				targets = append(targets, m[1])
			}
			if m := referenceLink.FindStringSubmatch(line); m != nil {
				targets = append(targets, m[1])
			}
			for _, t := range targets {
				if file, ok := linkedFile(root, path, t); ok {
					if _, err := os.Stat(file); err != nil {
						found = append(found, fmt.Sprintf("%s:%d: links to %s, which doesn't exist", rel(root, path), n, t))
					}
				}
			}
		}
		_ = f.Close()
		if err := sc.Err(); err != nil {
			return fmt.Errorf("%s: %w", rel(root, path), err)
		}
	}
	return problems(RuleDocLinks, found)
}

// linkedFile returns the file a relative link names, or false for a link
// that names none in the repository.
func linkedFile(root, from, target string) (string, bool) {
	if hasScheme.MatchString(target) || strings.HasPrefix(target, "#") || strings.HasPrefix(target, "//") {
		return "", false
	}
	target, _, _ = strings.Cut(target, "#")
	target, _, _ = strings.Cut(target, "?")
	if target == "" {
		return "", false
	}
	if unescaped, err := url.PathUnescape(target); err == nil {
		target = unescaped
	}
	if strings.HasPrefix(target, "/") {
		return filepath.Join(root, filepath.FromSlash(target)), true
	}
	return filepath.Join(filepath.Dir(from), filepath.FromSlash(target)), true
}
