package appdir

import (
	"io/fs"
	"testing"
	"testing/fstest"

	"github.com/argoproj/argo-cd/v3/pkg/apis/application/v1alpha1"
	"github.com/stretchr/testify/assert"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

const (
	liveRepo  = "https://github.com/example/infra-live.git"
	chartRepo = "https://github.com/example/platform-chart.git"
)

func valuesSource() v1alpha1.ApplicationSource {
	return v1alpha1.ApplicationSource{RepoURL: liveRepo, TargetRevision: "main", Ref: "values"}
}

func multiSourceApp(name string, sources ...v1alpha1.ApplicationSource) *v1alpha1.Application {
	return &v1alpha1.Application{
		ObjectMeta: metav1.ObjectMeta{Name: name},
		Spec:       v1alpha1.ApplicationSpec{Sources: sources},
	}
}

func gitChart(helm *v1alpha1.ApplicationSourceHelm) v1alpha1.ApplicationSource {
	return v1alpha1.ApplicationSource{RepoURL: chartRepo, TargetRevision: "main", Path: "cluster", Helm: helm}
}

func appsFor(v2a VcsToArgoMap, repo string, changed ...string) []string {
	names := []string{}
	for _, app := range v2a.GetAppsInRepo(repo).FindAppsBasedOnChangeList(changed, "main") {
		names = append(names, app.Name)
	}
	return names
}

func TestMultiSourceMatching(t *testing.T) {
	withValues := func(files ...string) *v1alpha1.ApplicationSourceHelm {
		return &v1alpha1.ApplicationSourceHelm{ValueFiles: files}
	}
	registryChart := v1alpha1.ApplicationSource{
		RepoURL: "https://charts.example.com", Chart: "platform", TargetRevision: "1.2.0",
		Helm: withValues("$values/clusters/prod.yaml"),
	}
	refWithPath := valuesSource()
	refWithPath.Path = "manifests"

	tests := map[string]struct {
		sources  []v1alpha1.ApplicationSource
		repo     string
		changed  string
		expected bool
	}{
		"referenced values file":              {[]v1alpha1.ApplicationSource{valuesSource(), registryChart}, liveRepo, "clusters/prod.yaml", true},
		"another cluster's values file":       {[]v1alpha1.ApplicationSource{valuesSource(), registryChart}, liveRepo, "clusters/dev.yaml", false},
		"unrelated file in the values repo":   {[]v1alpha1.ApplicationSource{valuesSource(), registryChart}, liveRepo, "aws/vpc/main.tf", false},
		"git chart, referenced values file":   {[]v1alpha1.ApplicationSource{valuesSource(), gitChart(withValues("$values/clusters/prod.yaml"))}, liveRepo, "clusters/prod.yaml", true},
		"git chart, its own repo":             {[]v1alpha1.ApplicationSource{valuesSource(), gitChart(withValues("$values/clusters/prod.yaml"))}, chartRepo, "cluster/Chart.yaml", true},
		"git chart's path in the values repo": {[]v1alpha1.ApplicationSource{valuesSource(), gitChart(withValues("$values/clusters/prod.yaml"))}, liveRepo, "cluster/Chart.yaml", false},
		"glob matches a values file":          {[]v1alpha1.ApplicationSource{valuesSource(), gitChart(withValues("$values/clusters/prod/*.yaml"))}, liveRepo, "clusters/prod/a.yaml", true},
		"glob ignores other dirs":             {[]v1alpha1.ApplicationSource{valuesSource(), gitChart(withValues("$values/clusters/prod/*.yaml"))}, liveRepo, "clusters/dev/a.yaml", false},
		"file parameter from the values repo": {[]v1alpha1.ApplicationSource{valuesSource(), gitChart(&v1alpha1.ApplicationSourceHelm{FileParameters: []v1alpha1.HelmFileParameter{{Name: "a", Path: "$values/files/a.txt"}}})}, liveRepo, "files/a.txt", true},
		"ref source that also has a path":     {[]v1alpha1.ApplicationSource{refWithPath, registryChart}, liveRepo, "manifests/a.yaml", true},
		"plain source at the repo root":       {[]v1alpha1.ApplicationSource{{RepoURL: liveRepo, TargetRevision: "main"}, registryChart}, liveRepo, "anything.yaml", true},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			v2a := NewVcsToArgoMap("user")
			v2a.AddApp(multiSourceApp("prod", tc.sources...))
			expected := []string{}
			if tc.expected {
				expected = []string{"prod"}
			}
			assert.Equal(t, expected, appsFor(v2a, tc.repo, tc.changed))
		})
	}
}

// The usual layout: a pinned chart first, then the repo that holds each cluster's values file.
func TestPinnedChartFirst(t *testing.T) {
	v2a := NewVcsToArgoMap("user")
	for _, cluster := range []string{"dev", "prod"} {
		chart := gitChart(&v1alpha1.ApplicationSourceHelm{ValueFiles: []string{"$values/clusters/" + cluster + ".yaml"}})
		chart.TargetRevision = "v1.2.0"
		v2a.AddApp(multiSourceApp(cluster, chart, valuesSource()))
	}

	assert.Equal(t, []string{"prod"}, appsFor(v2a, liveRepo, "clusters/prod.yaml"))
	assert.Empty(t, appsFor(v2a, liveRepo, "aws/vpc/main.tf"))
}

func TestMultiSourceUpdateDropsOldPaths(t *testing.T) {
	app := func(file string) *v1alpha1.Application {
		return multiSourceApp("prod", valuesSource(), gitChart(&v1alpha1.ApplicationSourceHelm{ValueFiles: []string{"$values/" + file}}))
	}
	v2a := NewVcsToArgoMap("user")
	v2a.AddApp(app("old.yaml"))
	v2a.UpdateApp(app("old.yaml"), app("new.yaml"))

	assert.Empty(t, appsFor(v2a, liveRepo, "old.yaml"))
	assert.Equal(t, []string{"prod"}, appsFor(v2a, liveRepo, "new.yaml"))
}

// matchedWithKustomize matches the way ArgocdMatcher does, with the kustomize walk merged in.
func matchedWithKustomize(v2a VcsToArgoMap, rootFS fs.FS, changed string) []string {
	names := []string{}
	directory := v2a.GetAppsInRepo(liveRepo).Union(v2a.WalkKustomizeApps(liveRepo, rootFS))
	for _, app := range directory.FindAppsBasedOnChangeList([]string{changed}, "main") {
		names = append(names, app.Name)
	}
	return names
}

func TestWalkKustomizeApps_MultiSource(t *testing.T) {
	rootFS := fstest.MapFS{
		"apps/prod/kustomization.yaml": {Data: []byte("resources: [../../base]\n")},
		"base/kustomization.yaml":      {Data: []byte("resources: [app.yaml]\n")},
		"base/app.yaml":                {},
	}
	chart := v1alpha1.ApplicationSource{
		RepoURL: "https://charts.example.com", Chart: "platform", TargetRevision: "1.2.0",
		Helm: &v1alpha1.ApplicationSourceHelm{ValueFiles: []string{"$values/clusters/prod.yaml"}},
	}
	overlay := v1alpha1.ApplicationSource{RepoURL: liveRepo, TargetRevision: "main", Path: "apps/prod"}

	tests := map[string]struct {
		sources  []v1alpha1.ApplicationSource
		changed  string
		expected []string
	}{
		"chart first, unrelated file":            {[]v1alpha1.ApplicationSource{chart, valuesSource()}, "aws/vpc/main.tf", []string{}},
		"values first, unrelated file":           {[]v1alpha1.ApplicationSource{valuesSource(), chart}, "aws/vpc/main.tf", []string{}},
		"chart first, its values file":           {[]v1alpha1.ApplicationSource{chart, valuesSource()}, "clusters/prod.yaml", []string{"prod"}},
		"base of an overlay that isn't first":    {[]v1alpha1.ApplicationSource{chart, valuesSource(), overlay}, "base/app.yaml", []string{"prod"}},
		"overlay that isn't first, unrelated":    {[]v1alpha1.ApplicationSource{chart, valuesSource(), overlay}, "aws/vpc/main.tf", []string{}},
		"git chart's path isn't in this repo":    {[]v1alpha1.ApplicationSource{gitChart(nil), valuesSource()}, "cluster/main.tf", []string{}},
		"plain source at the root still matches": {[]v1alpha1.ApplicationSource{{RepoURL: liveRepo, TargetRevision: "main"}, chart}, "aws/vpc/main.tf", []string{"prod"}},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			v2a := NewVcsToArgoMap("user")
			v2a.AddApp(multiSourceApp("prod", tc.sources...))
			assert.Equal(t, tc.expected, matchedWithKustomize(v2a, rootFS, tc.changed))
		})
	}
}
