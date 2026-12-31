//go:build sitecheck

package main

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/net/html"
)

// Run after Zola. Markdown link checks cannot see navigation and assets added
// by templates or catch a link that silently drops the GitHub Pages prefix.
func TestPublishedSite(t *testing.T) {
	const base = "https://hupe1980.github.io/snowplane/"
	site, err := url.Parse(base)
	require.NoError(t, err)
	public := os.DirFS("../../site/public")
	ids := map[string]map[string]bool{}
	links := map[string][]string{}
	titles, descriptions := map[string]string{}, map[string]string{}
	err = fs.WalkDir(public, ".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() || filepath.Ext(path) != ".html" {
			return err
		}
		data, err := fs.ReadFile(public, path)
		require.NoError(t, err)
		tree, err := html.ParseWithOptions(bytes.NewReader(data), html.ParseOptionEnableScripting(false))
		require.NoError(t, err)
		ids[path] = map[string]bool{}
		var title, description, canonical string
		var pageType string
		var questions, answers []string
		var visible []string
		var headings int
		var redirect bool
		for n := range tree.Descendants() {
			if n.Type != html.ElementNode {
				continue
			}
			attr := map[string]string{}
			for _, a := range n.Attr {
				attr[a.Key] = a.Val
			}
			if id := attr["id"]; id != "" {
				require.False(t, ids[path][id], "%s has duplicate id %q", path, id)
				ids[path][id] = true
			}
			for _, key := range []string{"href", "src", "data-search"} {
				if link := attr[key]; link != "" {
					links[path] = append(links[path], link)
				}
			}
			switch n.Data {
			case "details":
				var b strings.Builder
				for child := range n.Descendants() {
					if child.Type == html.TextNode {
						b.WriteString(child.Data)
					}
				}
				visible = append(visible, strings.Join(strings.Fields(b.String()), " "))
			case "h1":
				headings++
			case "title":
				if n.Parent.Data == "head" && n.FirstChild != nil {
					title = n.FirstChild.Data
				}
			case "meta":
				if attr["name"] == "description" {
					description = attr["content"]
				}
				if strings.EqualFold(attr["http-equiv"], "refresh") {
					redirect = true
				}
			case "link":
				if attr["rel"] == "canonical" {
					canonical = attr["href"]
				}
			case "script":
				if attr["type"] == "application/ld+json" && n.FirstChild != nil {
					var structured struct {
						URL, Description string
						Type             string `json:"@type"`
						MainEntity       []struct {
							Name           string
							AcceptedAnswer struct{ Text string }
						}
					}
					require.NoError(t, json.Unmarshal([]byte(n.FirstChild.Data), &structured), path)
					require.Equal(t, base+strings.TrimSuffix(path, "index.html"), structured.URL, path)
					if structured.Type == "FAQPage" {
						for _, q := range structured.MainEntity {
							questions = append(questions, q.Name)
							answers = append(answers, q.AcceptedAnswer.Text)
						}
					} else {
						pageType = structured.Type
						require.Equal(t, description, structured.Description, path)
					}
				}
			}
		}
		if redirect || path == "404.html" {
			return nil
		}
		expected := base + strings.TrimSuffix(path, "index.html")
		require.Equal(t, 1, headings, path)
		require.Equal(t, expected, canonical, path)
		if path == "index.html" {
			require.Equal(t, "SoftwareApplication", pageType)
			require.NotEmpty(t, questions)
			require.Len(t, visible, len(questions))
			for i, question := range questions {
				require.NotEmpty(t, question)
				require.NotEmpty(t, answers[i])
				require.Contains(t, visible[i], question)
				require.Contains(t, visible[i], answers[i])
			}
		} else {
			require.Equal(t, "TechArticle", pageType, path)
		}
		require.NotEmpty(t, title, path)
		require.NotEmpty(t, description, path)
		require.Empty(t, titles[title], "duplicate title on %s", path)
		require.Empty(t, descriptions[description], "duplicate description on %s", path)
		titles[title], descriptions[description] = path, path
		return nil
	})
	require.NoError(t, err)
	require.Contains(t, ids, "index.html")
	for page, targets := range links {
		from, err := site.Parse(strings.TrimSuffix(page, "index.html"))
		require.NoError(t, err)
		for _, link := range targets {
			to, err := from.Parse(link)
			require.NoError(t, err, "%s links to %s", page, link)
			if to.Host != site.Host {
				continue
			}
			target, ok := strings.CutPrefix(to.Path, site.Path)
			require.True(t, ok, "%s links outside %s at %s", page, base, link)
			if target == "" || strings.HasSuffix(target, "/") {
				target += "index.html"
			}
			_, err = fs.Stat(public, target)
			require.NoError(t, err, "%s links to %s", page, link)
			if to.Fragment != "" {
				require.True(t, ids[target][to.Fragment], "%s links to missing anchor %s", page, link)
			}
		}
	}
	t.Logf("Checked %d published pages", len(titles))
}
