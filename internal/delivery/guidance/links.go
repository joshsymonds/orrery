package guidance

import (
	"net/url"
	"path"
	"regexp"
	"strings"
)

// link matches the target of a Markdown link, inline or by reference.
var link = regexp.MustCompile(`\]\(\s*<?([^)<>\s]+)|(?m)^ {0,3}\[[^\]]+\]:\s*<?([^<>\s]+)`)

// Links returns the repository paths that the document at name links to, in order. Addresses of other sites and links
// within the document are not paths. A target outside the repository is left out.
func Links(name, text string) []string {
	var out []string
	seen := map[string]bool{name: true}
	for _, match := range link.FindAllStringSubmatch(text, -1) {
		target, err := url.Parse(match[1] + match[2])
		if err != nil || target.Scheme != "" || target.Host != "" || target.Path == "" {
			continue
		}
		file := path.Join(path.Dir(name), target.Path)
		if strings.HasPrefix(target.Path, "/") {
			file = strings.TrimPrefix(path.Clean(target.Path), "/")
		}
		if !local(file) || seen[file] {
			continue
		}
		seen[file] = true
		out = append(out, file)
	}
	return out
}
