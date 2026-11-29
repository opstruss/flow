// Package template holds the files that opstruss-flow writes, embedded in
// the binary so that they always come from the version that writes them.
package template

import (
	"bytes"
	"embed"
	"io/fs"
	"sort"
	"strings"
	"text/template"
)

//go:embed init
var initFS embed.FS

// Repo is a repository that init writes into opstruss-flow.yaml.
type Repo struct {
	Name, URL string
}

// Init is what init writes into a new workspace.
type Init struct {
	Name   string
	Team   string
	Listen string
	// Uses is the source of the catalog: a release, or a path for --dev.
	Uses  string
	Repos []Repo
}

// File is a file of a new workspace.
type File struct {
	Path    string
	Content []byte
}

// InitFiles are the files of a new workspace, in the order that init
// writes them. A file whose name ends in .tmpl is filled from data, with
// [[ ]] so that the ${{ }} of OpsTruss and the {{ }} of opstruss-flow.yaml
// stay as they are.
func InitFiles(data Init) ([]File, error) {
	var files []File
	err := fs.WalkDir(initFS, "init", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := initFS.ReadFile(path)
		if err != nil {
			return err
		}
		name := strings.TrimPrefix(path, "init/")
		if strings.HasSuffix(name, ".tmpl") {
			name = strings.TrimSuffix(name, ".tmpl")
			t, err := template.New(name).Delims("[[", "]]").Option("missingkey=error").Parse(string(b))
			if err != nil {
				return err
			}
			var out bytes.Buffer
			if err := t.Execute(&out, data); err != nil {
				return err
			}
			b = out.Bytes()
		}
		// A file named gitignore is .gitignore: a dot file would be left
		// out of the embedded files.
		if name == "gitignore" {
			name = ".gitignore"
		}
		files = append(files, File{Path: name, Content: b})
		return nil
	})
	order := map[string]int{"opstruss-flow.yaml": 1, "opstruss.yaml": 2}
	sort.SliceStable(files, func(i, j int) bool {
		oi, oj := order[files[i].Path], order[files[j].Path]
		if oi == 0 {
			oi = 99
		}
		if oj == 0 {
			oj = 99
		}
		return oi < oj
	})
	return files, err
}
