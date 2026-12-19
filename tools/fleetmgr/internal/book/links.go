package book

import (
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// Files is every page whose links are checked, by path: the book's pages as
// they will be, the guide's other Markdown files as they are, and the README
// above the guide. SUMMARY.md is left out: its entries are checked as entries.
func (self *Book) Files() (map[string]string, error) {
	files := map[string]string{}
	entries, err := os.ReadDir(self.Dir)
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".md") || e.Name() == Summary {
			continue
		}
		text, err := os.ReadFile(filepath.Join(self.Dir, e.Name()))
		if err != nil {
			return nil, err
		}
		files[filepath.Join(self.Dir, e.Name())] = string(text)
	}
	for name, text := range self.Pages {
		files[filepath.Join(self.Dir, name)] = text
	}
	readme := filepath.Join(filepath.Dir(self.Dir), "README.md")
	if text, err := os.ReadFile(readme); err == nil {
		files[readme] = string(text)
	}
	return files, nil
}

// Links checks the relative links of the Markdown files given, by path, and
// the files their HTML images name: each must point at a file or a
// directory, given or on disk, and an anchor in a Markdown file at one of
// its headings. Links in fenced code, in code spans and in the blocks the
// book writes itself are left out, as are web and mail addresses. Files given
// that are not Markdown, such as pictures, are only there to be linked to.
func Links(files map[string]string) []Problem {
	var problems []Problem
	anchors := map[string]map[string]bool{}
	anchorsOf := func(path string) map[string]bool {
		if a, ok := anchors[path]; ok {
			return a
		}
		text, ok := files[path]
		if !ok {
			b, _ := os.ReadFile(path)
			text = string(b)
		}
		a := map[string]bool{}
		for _, h := range headings(lines(text)) {
			a[h.anchor] = true
		}
		anchors[path] = a
		return a
	}
	paths := make([]string, 0, len(files))
	for p := range files {
		paths = append(paths, p)
	}
	slices.Sort(paths)
	for _, path := range paths {
		if !strings.HasSuffix(path, ".md") {
			continue
		}
		ls := lines(files[path])
		code := codeLines(ls)
		end := ""
		for i, l := range ls {
			t := strings.TrimSpace(l)
			switch {
			case code[i]:
				continue
			case end != "":
				if t == end {
					end = ""
				}
				continue
			case strings.HasPrefix(t, "<!-- book:"):
				if name, _, ok := strings.Cut(strings.TrimPrefix(t, "<!-- book:"), " "); ok {
					end = "<!-- /book:" + name + " -->"
				}
				continue
			}
			for _, target := range targets(l) {
				if target == "" || strings.HasPrefix(target, "http://") || strings.HasPrefix(target, "https://") || strings.HasPrefix(target, "mailto:") {
					continue
				}
				file, anchor, _ := strings.Cut(target, "#")
				if f, err := url.PathUnescape(file); err == nil {
					file = f
				}
				to := path
				if file != "" {
					to = filepath.Join(filepath.Dir(path), filepath.FromSlash(file))
				}
				if _, given := files[to]; !given {
					if _, err := os.Stat(to); err != nil {
						problems = append(problems, Problem{path, i + 1, "links to " + target + ", which does not exist"})
						continue
					}
				}
				if anchor != "" && strings.HasSuffix(to, ".md") && !anchorsOf(to)[anchor] {
					problems = append(problems, Problem{path, i + 1, "links to " + target + ", which is not a heading there"})
				}
			}
		}
	}
	return problems
}

// htmlSource is an image's file in HTML, such as a picture's: src="…" or
// srcset="…".
var htmlSource = regexp.MustCompile(`\b(?:src|srcset)="([^"]*)"`)

// targets are what a line links to: each Markdown link's target, and each
// file an HTML image names, of a srcset each candidate's address.
func targets(l string) []string {
	masked := maskCode(l)
	var out []string
	for _, m := range link.FindAllStringSubmatchIndex(masked, -1) {
		out = append(out, strings.Trim(l[m[4]:m[5]], "<>"))
	}
	for _, m := range htmlSource.FindAllStringSubmatchIndex(masked, -1) {
		for _, c := range strings.Split(l[m[2]:m[3]], ",") {
			if f := strings.Fields(c); len(f) > 0 {
				out = append(out, f[0])
			}
		}
	}
	return out
}
