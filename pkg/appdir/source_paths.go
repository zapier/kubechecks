package appdir

import (
	"path/filepath"
	"strings"

	"github.com/argoproj/argo-cd/v3/pkg/apis/application/v1alpha1"
	"github.com/zapier/kubechecks/pkg"
)

// sourcePaths returns the directories and files in repoURL that the app is rendered from.
func sourcePaths(app v1alpha1.Application, repoURL string) (dirs, files []string) {
	sources := getSources(app)

	refs := make(map[string]v1alpha1.ApplicationSource)
	for _, src := range sources {
		if src.Ref != "" {
			refs["$"+src.Ref] = src
		}
	}

	addFile := func(src v1alpha1.ApplicationSource, file string) {
		dir := src.Path
		if name, rest, found := strings.Cut(file, "/"); found {
			// "$ref/file" is relative to the root of the ref's repo, not to its path.
			if ref, ok := refs[name]; ok {
				src, dir, file = ref, "", rest
			}
		}
		if !pkg.AreSameRepos(src.RepoURL, repoURL) {
			return
		}

		path := filepath.Join(dir, file)
		if i := strings.IndexAny(path, "*?[{"); i >= 0 {
			// Files are matched exactly, so watch the directory that a glob starts from.
			dirs = append(dirs, filepath.Dir(path[:i]+"x"))
			return
		}
		files = append(files, path)
	}

	for _, src := range sources {
		// An empty path means the whole repo, except in a source that only provides values files.
		refOnly := src.Ref != "" && src.Path == ""
		if !refOnly && pkg.AreSameRepos(src.RepoURL, repoURL) {
			dirs = append(dirs, src.Path)
		}

		if src.Helm == nil {
			continue
		}
		for _, param := range src.Helm.FileParameters {
			addFile(src, param.Path)
		}
		for _, valueFile := range src.Helm.ValueFiles {
			addFile(src, valueFile)
		}
	}

	return dirs, files
}
