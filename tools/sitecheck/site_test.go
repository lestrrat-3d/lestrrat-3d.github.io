package sitecheck_test

import (
	"fmt"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"golang.org/x/net/html"
)

type link struct{ source, href string }
type page struct {
	ids   map[string]bool
	links []link
	nav   []string
}

func attr(n *html.Node, name string) (string, bool) {
	for _, a := range n.Attr {
		if a.Key == name {
			return a.Val, true
		}
	}
	return "", false
}

func parsePage(name string, data string) (page, []string) {
	p := page{ids: make(map[string]bool)}
	doc, err := html.Parse(strings.NewReader(data))
	if err != nil {
		return p, []string{err.Error()}
	}
	var problems []string
	var navCount, currentCount int
	var walk func(*html.Node, bool)
	walk = func(n *html.Node, inNav bool) {
		if n.Type == html.ElementNode {
			if id, ok := attr(n, "id"); ok {
				if p.ids[id] {
					problems = append(problems, "duplicate id: "+id)
				}
				p.ids[id] = true
			}
			class, _ := attr(n, "class")
			if n.Data == "nav" && class == "site-nav" {
				inNav = true
				navCount++
			}
			if n.Data == "img" {
				if _, ok := attr(n, "alt"); !ok {
					problems = append(problems, "image missing alt")
				}
			}
			if n.Data == "a" {
				if href, ok := attr(n, "href"); ok {
					p.links = append(p.links, link{name, href})
					if inNav {
						var label strings.Builder
						var text func(*html.Node)
						text = func(child *html.Node) {
							if child.Type == html.TextNode {
								label.WriteString(child.Data)
							}
							for c := child.FirstChild; c != nil; c = c.NextSibling {
								text(c)
							}
						}
						text(n)
						p.nav = append(p.nav, href+" "+strings.TrimSpace(label.String()))
						if current, ok := attr(n, "aria-current"); ok && current == "page" {
							currentCount++
							if filepath.Clean(filepath.Join(filepath.Dir(name), href)) != filepath.Clean(name) {
								problems = append(problems, "current link does not point to this page")
							}
						}
					}
				}
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c, inNav)
		}
	}
	walk(doc, false)
	if navCount != 1 {
		problems = append(problems, fmt.Sprintf("got %d navs", navCount))
	}
	if currentCount != 1 {
		problems = append(problems, fmt.Sprintf("got %d current pages", currentCount))
	}
	return p, problems
}

func checkSidebar(data string) []string {
	doc, err := html.Parse(strings.NewReader(data))
	if err != nil {
		return []string{err.Error()}
	}
	var headings []string
	var lists [][]string
	var problems []string
	var navs int
	var walk func(*html.Node, bool, int)
	walk = func(n *html.Node, inSidebar bool, list int) {
		if n.Type == html.ElementNode {
			class, _ := attr(n, "class")
			if n.Data == "nav" && class == "page-sidebar" {
				navs++
				inSidebar = true
				if label, _ := attr(n, "aria-label"); label != "On this page" {
					problems = append(problems, "sidebar missing label")
				}
			}
			if _, ok := attr(n, "data-page-section"); ok {
				id, hasID := attr(n, "id")
				if !hasID || len(n.Data) != 2 || n.Data[0] != 'h' || n.Data[1] < '1' || n.Data[1] > '6' {
					problems = append(problems, "page section must be a heading with an id")
				} else {
					headings = append(headings, "#"+id)
				}
			}
			if inSidebar && n.Data == "ul" {
				lists = append(lists, nil)
				list = len(lists) - 1
			}
			if inSidebar && n.Data == "a" {
				href, ok := attr(n, "href")
				if !ok || list < 0 {
					problems = append(problems, "sidebar link missing list or href")
				} else {
					lists[list] = append(lists[list], href)
				}
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c, inSidebar, list)
		}
	}
	walk(doc, false, -1)
	if navs == 0 && len(headings) == 0 {
		return problems
	}
	if navs != 1 || len(lists) != 2 || len(headings) == 0 {
		return append(problems, "expected one sidebar, two lists, and headings")
	}
	for _, list := range lists {
		if !reflect.DeepEqual(list, headings) {
			problems = append(problems, "sidebar links differ from section headings")
		}
	}
	return problems
}

func checkLink(root string, l link, pages map[string]page) error {
	u, err := url.Parse(l.href)
	if err != nil {
		return fmt.Errorf("invalid link %q: %w", l.href, err)
	}
	if strings.EqualFold(u.Hostname(), "lestrrat-3d.github.io") {
		return fmt.Errorf("use a relative link for %q", l.href)
	}
	if u.IsAbs() || u.Host != "" {
		return nil
	}
	target := l.source
	if strings.HasPrefix(u.Path, "/") {
		if cleaned := path.Clean("." + u.Path); cleaned == ".." || strings.HasPrefix(cleaned, "../") {
			return fmt.Errorf("link escapes site root: %q", l.href)
		}
		target = filepath.Join(root, filepath.FromSlash(strings.TrimPrefix(u.Path, "/")))
	} else if u.Path != "" {
		target = filepath.Join(filepath.Dir(l.source), filepath.FromSlash(u.Path))
	}
	if rel, err := filepath.Rel(root, target); err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
		return fmt.Errorf("link escapes site root: %q", l.href)
	}
	info, err := os.Stat(target)
	if err != nil {
		return fmt.Errorf("missing %q: %w", l.href, err)
	}
	if info.IsDir() {
		target = filepath.Join(target, "index.html")
		info, err := os.Stat(target)
		if err != nil || !info.Mode().IsRegular() {
			return fmt.Errorf("missing regular index for %q", l.href)
		}
	}
	if u.Fragment != "" {
		dest, ok := pages[filepath.Clean(target)]
		if !ok {
			data, err := os.ReadFile(target)
			if err != nil {
				return fmt.Errorf("read %q: %w", l.href, err)
			}
			dest, _ = parsePage(target, string(data))
		}
		if !dest.ids[u.Fragment] {
			return fmt.Errorf("missing fragment %q", l.href)
		}
	}
	return nil
}

func TestSite(t *testing.T) {
	root := filepath.Join("..", "..")
	names, err := filepath.Glob(filepath.Join(root, "*.html"))
	if err != nil || len(names) == 0 {
		t.Fatalf("find pages: %v", err)
	}
	pages := make(map[string]page)
	var reference []string
	for _, name := range names {
		data, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		p, problems := parsePage(name, string(data))
		problems = append(problems, checkSidebar(string(data))...)
		for _, problem := range problems {
			t.Errorf("%s: %s", name, problem)
		}
		if reference == nil {
			reference = p.nav
		} else if !reflect.DeepEqual(reference, p.nav) {
			t.Errorf("%s: navigation differs", name)
		}
		pages[filepath.Clean(name)] = p
	}
	for _, p := range pages {
		for _, l := range p.links {
			if err := checkLink(root, l, pages); err != nil {
				t.Errorf("%s: %s", l.source, err)
			}
		}
	}
}

func TestCheckLink(t *testing.T) {
	parent := t.TempDir()
	root := filepath.Join(parent, "site")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(parent, "x"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	index := filepath.Join(root, "index.html")
	if err := os.WriteFile(index, []byte(`<p id="present">`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "images", "index.html"), 0700); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		href      string
		wantError bool
	}{
		{"https://lestrrat-3d.github.io/review-missing-page.html", true},
		{"https://lestrrat-3d.github.io/../x", true},
		{"/../x", true},
		{"../x", true},
		{"images/", true},
		{"images/index.html/", true},
		{"#present", false},
	} {
		t.Run(tc.href, func(t *testing.T) {
			err := checkLink(root, link{index, tc.href}, nil)
			if (err != nil) != tc.wantError {
				t.Fatalf("checkLink(%q) = %v, want error %t", tc.href, err, tc.wantError)
			}
		})
	}
}

func TestParsePageFindsErrors(t *testing.T) {
	_, problems := parsePage("fixture.html", `<nav class="site-nav"><a href="x">x</a></nav><img src="x"><p id="a"></p><p id="a"></p>`)
	if len(problems) != 3 {
		t.Fatalf("got %d problems, want 3: %v", len(problems), problems)
	}
}

func TestSidebarHeadingCheck(t *testing.T) {
	valid := `<nav class="page-sidebar" aria-label="On this page"><ul><li><a href="#one">One</a></li></ul><ul><li><a href="#one">One</a></li></ul></nav><h2 id="one" data-page-section>One</h2>`
	if got := checkSidebar(valid); len(got) != 0 {
		t.Fatalf("valid sidebar: %v", got)
	}
	for _, input := range []string{
		strings.Replace(valid, `id="one"`, `id="other"`, 1),
		strings.Replace(valid, `<h2 id="one"`, `<p id="one"`, 1),
		strings.Replace(valid, `href="#one"`, `href="#other"`, 1),
	} {
		if got := checkSidebar(input); len(got) == 0 {
			t.Fatal("invalid sidebar passed")
		}
	}
}

func TestLegacyFragments(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "index.html"))
	if err != nil {
		t.Fatal(err)
	}
	source := string(data)
	for _, tc := range []struct{ id, page string }{
		{"units", "libraries.html"}, {"r3", "libraries.html"}, {"sketch", "libraries.html"},
		{"solidlens", "libraries.html"}, {"kinetograph", "libraries.html"}, {"step", "libraries.html"},
		{"decad", "decad.html"}, {"decad-gallery", "gallery.html"},
		{"gear-generator", "gallery.html"}, {"decad-viewer", "viewer.html"},
	} {
		t.Run(tc.id, func(t *testing.T) {
			fallback := fmt.Sprintf(`<p id="%s"><a href="%s#%s">`, tc.id, tc.page, tc.id)
			if !strings.Contains(source, fallback) {
				t.Errorf("missing fallback link to %s#%s", tc.page, tc.id)
			}
			if !strings.Contains(source, "['"+tc.id+"', '"+tc.page+"']") {
				t.Errorf("missing redirect for %s to %s", tc.id, tc.page)
			}
		})
	}
}
