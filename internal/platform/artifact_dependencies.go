package platform

import (
	"bytes"
	"net/url"
	"path"
	"regexp"
	"strings"

	"agentworkspace/internal/workspacefs"

	"golang.org/x/net/html"
)

const artifactResourceLimit = 256

var (
	styleResource  = regexp.MustCompile(`(?i)/\*(?s:.*?)\*/|(?:url\(\s*|@import\s+)["']?([^"'()\r\n]+?)["']?\s*(?:\)|;|$)`)
	moduleResource = regexp.MustCompile(`//[^\n]*|/\*(?s:.*?)\*/|(?:\b(import|from|fetch|URL)\s*\(?\s*|\.\s*(src|poster)\s*=\s*)["']([^"'\r\n]+)["']|"(?:\\.|[^"\\\n])*"|'(?:\\.|[^'\\\n])*'`)
	markdownImage  = regexp.MustCompile(`!\[[^\]\n]*\]\(\s*(?:<([^>\n]+)>|([^\s)]+))`)
)

func artifactExtension(name string) string {
	return strings.ToLower(path.Ext(name))
}

func artifactEntry(name string) bool {
	switch artifactExtension(name) {
	case ".html", ".htm", ".md", ".markdown":
		return true
	}
	return false
}

func artifactResourceName(entry, from, ref string) string {
	u, err := url.Parse(strings.TrimSpace(ref))
	if err != nil || u.Scheme != "" || u.Host != "" || u.Opaque != "" || u.Path == "" || path.IsAbs(u.Path) || strings.ContainsAny(u.Path, "\\:") {
		return ""
	}
	name := path.Join(path.Dir(from), u.Path)
	if dir := path.Dir(entry); dir != "." && !strings.HasPrefix(name, dir+"/") {
		return ""
	}
	if name == entry || strings.HasPrefix(name, ".") || strings.Contains(name, "/.") || !workspacefs.ArtifactPath(name) {
		return ""
	}
	switch artifactExtension(name) {
	case ".png", ".jpg", ".jpeg", ".gif", ".apng", ".avif", ".bmp", ".webp", ".ico", ".svg":
		return name
	}
	if ext := artifactExtension(entry); ext == ".md" || ext == ".markdown" {
		return ""
	}
	switch artifactExtension(name) {
	case ".css", ".js", ".mjs", ".json", ".woff", ".woff2", ".ttf", ".otf", ".eot",
		".webm", ".mp4", ".ogg", ".mp3", ".wav", ".m4a", ".aac", ".vtt":
		return name
	}
	return ""
}

func artifactDependencies(entry, from string, body []byte) []string {
	var names []string
	add := func(base, ref string) {
		if name := artifactResourceName(entry, base, ref); name != "" {
			names = append(names, name)
		}
	}
	style := func(data []byte) {
		for _, m := range styleResource.FindAllSubmatch(data, artifactResourceLimit+1) {
			add(from, string(m[1]))
		}
	}
	module := func(data []byte) {
		for len(data) > 0 {
			m := moduleResource.FindSubmatchIndex(data)
			if m == nil {
				break
			}
			match := data[:m[1]]
			data = data[m[1]:]
			if m[6] < 0 {
				continue
			}
			base := from
			if m[4] >= 0 || m[2] >= 0 && string(match[m[2]:m[3]]) == "fetch" {
				base = entry
			}
			add(base, string(match[m[6]:m[7]]))
			if len(names) > artifactResourceLimit {
				break
			}
		}
	}
	switch artifactExtension(from) {
	case ".js", ".mjs":
		module(body)
	case ".css":
		style(body)
	case ".md", ".markdown":
		for _, m := range markdownImage.FindAllSubmatch(body, artifactResourceLimit+1) {
			add(entry, string(m[1])+string(m[2]))
		}
	case ".htm", ".html":
		z := html.NewTokenizer(bytes.NewReader(body))
		var element string
		for len(names) <= artifactResourceLimit {
			switch z.Next() {
			case html.ErrorToken:
				return names
			case html.StartTagToken, html.SelfClosingTagToken:
				token := z.Token()
				element = token.Data
				for _, a := range token.Attr {
					switch {
					case a.Key == "style":
						style([]byte(a.Val))
					case a.Key == "src" && (element == "script" || element == "img" || element == "audio" || element == "video" || element == "source" || element == "track"),
						a.Key == "href" && (element == "link" || element == "image"), a.Key == "poster" && element == "video":
						add(entry, a.Val)
					case a.Key == "srcset" && (element == "source" || element == "img"):
						for item := range strings.SplitSeq(a.Val, ",") {
							if f := strings.Fields(item); len(f) > 0 {
								add(entry, f[0])
							}
						}
					}
				}
			case html.EndTagToken:
				element = ""
			case html.TextToken:
				switch element {
				case "style":
					style(z.Text())
				case "script":
					module(z.Text())
				}
			}
		}
	}
	return names
}
