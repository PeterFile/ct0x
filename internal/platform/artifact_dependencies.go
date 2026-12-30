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

type resourceKind uint16

const (
	resourceImage resourceKind = 1 << iota
	resourceCSS
	resourceScript
	resourceData
	resourceFont
	resourceAudio
	resourceVideo
	resourceCaption
)

var (
	styleResource  = regexp.MustCompile(`(?i)/\*(?s:.*?)(?:\*/|$)|(@import)\s+(?:url\(\s*)?["']?([^"'()\s;]+)["']?|\burl\(\s*["']?([^"'()\r\n]+?)["']?\s*\)|"(?:\\.|[^"\\])*"|'(?:\\.|[^'\\])*'`)
	moduleResource = regexp.MustCompile(`//[^\r\n]*|/\*(?s:.*?)(?:\*/|$)|\x60(?:\\(?s:.)|[^\x60\\])*(?:\x60|$)|"(?:\\(?s:.)|[^"\\])*(?:"|$)|'(?:\\(?s:.)|[^'\\])*(?:'|$)|/(?:\\.|[^/\\\r\n])+/[a-z]*|\b(fetch|import)\s*\(\s*["']([^"'\r\n]+)["']\s*[,)]|\b(?:import|from)\s*["']([^"'\r\n]+)["']|\bnew\s+URL\(\s*["']([^"'\r\n]+)["']\s*,\s*import\.meta\.url\s*\)|\.\s*(?:src|poster)\s*=\s*["']([^"'\r\n]+)["']\s*(?:;|\n|$)`)
	markdownImage  = regexp.MustCompile(`\\.|<!--(?s:.*?)(?:-->|$)|!\[[^\]\n]*\]\(\s*(?:<([^>\n]+)>|([^\s)]+))|\x60+`)
)

func artifactExtension(name string) string { return strings.ToLower(path.Ext(name)) }

func artifactEntry(name string) bool {
	switch artifactExtension(name) {
	case ".html", ".htm", ".md", ".markdown", ".mdown", ".mkd", ".mdx":
		return true
	}
	return false
}

func artifactResourceKind(name string) resourceKind {
	switch artifactExtension(name) {
	case ".png", ".jpg", ".jpeg", ".gif", ".apng", ".avif", ".bmp", ".webp", ".ico", ".svg":
		return resourceImage
	case ".css":
		return resourceCSS
	case ".js", ".mjs":
		return resourceScript
	case ".json":
		return resourceData
	case ".woff", ".woff2", ".ttf", ".otf", ".eot":
		return resourceFont
	case ".ogg", ".mp3", ".wav", ".m4a", ".aac":
		return resourceAudio
	case ".mp4", ".webm":
		return resourceVideo
	case ".vtt":
		return resourceCaption
	}
	return 0
}

func artifactResourceName(entry, from, ref string, kinds resourceKind) string {
	u, err := url.Parse(strings.TrimSpace(ref))
	if err != nil || u.Scheme != "" || u.Host != "" || u.Opaque != "" || u.Path == "" || path.IsAbs(u.Path) || strings.ContainsAny(u.Path, "\\:") {
		return ""
	}
	name := path.Join(path.Dir(from), u.Path)
	if dir := path.Dir(entry); dir != "." && !strings.HasPrefix(name, dir+"/") {
		return ""
	}
	if name == entry || strings.HasPrefix(name, ".") || strings.Contains(name, "/.") || !workspacefs.ArtifactPath(name) || artifactResourceKind(name)&kinds == 0 {
		return ""
	}
	return name
}

func artifactDependencies(entry, from string, body []byte) []string {
	if !artifactEntry(entry) || !workspacefs.ArtifactPath(entry) || !workspacefs.ArtifactPath(from) {
		return nil
	}
	var names []string
	add := func(base, ref string, kinds resourceKind) {
		if len(names) > artifactResourceLimit {
			return
		}
		if name := artifactResourceName(entry, base, ref, kinds); name != "" {
			names = append(names, name)
		}
	}
	style := func(data []byte) {
		for len(data) > 0 && len(names) <= artifactResourceLimit {
			m := styleResource.FindSubmatchIndex(data)
			if m == nil {
				return
			}
			if m[4] >= 0 {
				add(from, string(data[m[4]:m[5]]), resourceCSS)
			} else if m[6] >= 0 {
				add(from, string(data[m[6]:m[7]]), resourceImage|resourceFont)
			}
			data = data[m[1]:]
		}
	}
	module := func(data []byte) {
		for len(data) > 0 && len(names) <= artifactResourceLimit {
			m := moduleResource.FindSubmatchIndex(data)
			if m == nil {
				return
			}
			switch {
			case m[4] >= 0 && string(data[m[2]:m[3]]) == "fetch":
				add(entry, string(data[m[4]:m[5]]), resourceData|resourceImage|resourceVideo|resourceAudio)
			case m[4] >= 0:
				add(from, string(data[m[4]:m[5]]), resourceScript)
			case m[6] >= 0:
				add(from, string(data[m[6]:m[7]]), resourceScript)
			case m[8] >= 0:
				add(from, string(data[m[8]:m[9]]), resourceImage|resourceFont|resourceAudio|resourceVideo|resourceData)
			case m[10] >= 0:
				add(entry, string(data[m[10]:m[11]]), resourceImage|resourceVideo|resourceAudio)
			}
			data = data[m[1]:]
		}
	}
	switch artifactExtension(from) {
	case ".js", ".mjs":
		module(body)
	case ".css":
		style(body)
	case ".md", ".markdown", ".mdown", ".mkd", ".mdx":
		markdownResources(body, func(name string) { add(entry, name, resourceImage) })
	case ".htm", ".html":
		z := html.NewTokenizer(bytes.NewReader(body))
		var inline string
		var templates int
		for len(names) <= artifactResourceLimit {
			switch z.Next() {
			case html.ErrorToken:
				return names
			case html.StartTagToken, html.SelfClosingTagToken:
				token := z.Token()
				if token.Data == "template" {
					templates++
				}
				if templates > 0 {
					continue
				}
				attrs := map[string]string{}
				for _, attr := range token.Attr {
					if _, ok := attrs[attr.Key]; !ok {
						attrs[attr.Key] = attr.Val
					}
				}
				style([]byte(attrs["style"]))
				switch token.Data {
				case "script":
					switch strings.ToLower(strings.TrimSpace(attrs["type"])) {
					case "", "module", "application/javascript", "text/javascript", "application/ecmascript", "text/ecmascript":
						if src, ok := attrs["src"]; ok {
							add(entry, src, resourceScript)
						} else {
							inline = "script"
						}
					}
				case "style":
					if t := strings.TrimSpace(attrs["type"]); t == "" || strings.EqualFold(t, "text/css") {
						inline = "style"
					}
				case "link":
					if strings.EqualFold(strings.TrimSpace(attrs["rel"]), "stylesheet") {
						if _, off := attrs["disabled"]; !off {
							add(entry, attrs["href"], resourceCSS)
						}
					}
				case "image":
					add(entry, attrs["href"], resourceImage)
				case "img", "source":
					kinds := resourceImage
					if token.Data == "source" {
						kinds = resourceVideo | resourceAudio
					}
					add(entry, attrs["src"], kinds)
					for item := range strings.SplitSeq(attrs["srcset"], ",") {
						if f := strings.Fields(item); len(f) > 0 {
							add(entry, f[0], resourceImage)
						}
					}
				case "video":
					add(entry, attrs["src"], resourceVideo)
					add(entry, attrs["poster"], resourceImage)
				case "audio":
					add(entry, attrs["src"], resourceAudio)
				case "track":
					add(entry, attrs["src"], resourceCaption)
				}
			case html.EndTagToken:
				if token := z.Token(); token.Data == "template" && templates > 0 {
					templates--
				}
				inline = ""
			case html.TextToken:
				switch inline {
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

func markdownResources(body []byte, add func(string)) {
	var fence string
	var inline int
	var comment bool
	for line := range strings.Lines(string(body)) {
		trim := strings.TrimLeft(line, " ")
		if len(line)-len(trim) >= 4 || strings.HasPrefix(trim, "\t") {
			continue
		}
		if fence != "" {
			if strings.HasPrefix(trim, fence) && strings.TrimSpace(strings.TrimLeft(trim, fence[:1])) == "" {
				fence = ""
			}
			continue
		}
		if comment {
			var end bool
			_, trim, end = strings.Cut(trim, "-->")
			if !end {
				continue
			}
			comment = false
		}
		if strings.HasPrefix(trim, "```") || strings.HasPrefix(trim, "~~~") {
			fence = trim[:len(trim)-len(strings.TrimLeft(trim, trim[:1]))]
			continue
		}
		if strings.TrimSpace(trim) == "" {
			inline = 0
			continue
		}
		for trim != "" {
			m := markdownImage.FindStringSubmatchIndex(trim)
			if m == nil {
				break
			}
			match := trim[m[0]:m[1]]
			switch {
			case match[0] == '`':
				if inline == 0 {
					inline = len(match)
				} else if inline == len(match) {
					inline = 0
				}
			case inline != 0:
			case strings.HasPrefix(match, "<!--"):
				comment = !strings.HasSuffix(match, "-->")
			case m[2] >= 0:
				add(trim[m[2]:m[3]])
			case m[4] >= 0:
				add(trim[m[4]:m[5]])
			}
			trim = trim[m[1]:]
		}
	}
}
