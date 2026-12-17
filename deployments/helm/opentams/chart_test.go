//go:build helm

package opentams_test

import (
	"bytes"
	"errors"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/amagioss/opentams/internal/config"
	"github.com/amagioss/opentams/pkg/jwtauth"
)

const (
	chartDir      = "."
	defaultValues = "ci/default-values.yaml"
	releaseName   = "rel"
	fullname      = "rel-opentams"
	gcFullname    = fullname + "-gc"
	chartLabel    = "opentams-0.2.0"
	appVersion    = "v0.1.0"
)

type manifest map[string]any

func requireHelm(t *testing.T) string {
	t.Helper()
	path, err := exec.LookPath("helm")
	if err != nil {
		t.Skip("helm is not on PATH")
	}
	return path
}

func render(t *testing.T, setArgs ...string) []manifest {
	t.Helper()
	helm := requireHelm(t)
	args := []string{"template", releaseName, chartDir, "--values", defaultValues}
	for _, s := range setArgs {
		args = append(args, "--set", s)
	}
	cmd := exec.CommandContext(t.Context(), helm, args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("helm %s: %v\n%s", strings.Join(args, " "), err, stderr.String())
	}

	var docs []manifest
	dec := yaml.NewDecoder(bytes.NewReader(out))
	for {
		var doc manifest
		err := dec.Decode(&doc)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatalf("decode rendered YAML: %v", err)
		}
		if doc != nil {
			docs = append(docs, doc)
		}
	}
	return docs
}

func lint(t *testing.T, setArgs ...string) error {
	t.Helper()
	return lintValues(t, "", setArgs...)
}

func lintValues(t *testing.T, valuesFile string, setArgs ...string) error {
	t.Helper()
	out, err := lintOutput(t, valuesFile, setArgs...)
	if err != nil {
		return errors.New(out)
	}
	return nil
}

func lintOutput(t *testing.T, valuesFile string, setArgs ...string) (string, error) {
	t.Helper()
	helm := requireHelm(t)
	args := []string{"lint", chartDir, "--values", defaultValues}
	if valuesFile != "" {
		args = append(args, "--values", valuesFile)
	}
	for _, s := range setArgs {
		args = append(args, "--set", s)
	}
	out, err := exec.CommandContext(t.Context(), helm, args...).CombinedOutput()
	return string(out), err
}

func find(t *testing.T, docs []manifest, kind, name string) manifest {
	t.Helper()
	for _, d := range docs {
		if d["kind"] == kind && str(d, "metadata", "name") == name {
			return d
		}
	}
	t.Fatalf("no %s %q in the render", kind, name)
	return nil
}

func asMap(v any) map[string]any {
	switch m := v.(type) {
	case manifest:
		return m
	case map[string]any:
		return m
	}
	return nil
}

func lookup(v any, path ...string) any {
	for _, key := range path {
		m := asMap(v)
		if m == nil {
			return nil
		}
		v = m[key]
	}
	return v
}

func str(v any, path ...string) string {
	s, _ := lookup(v, path...).(string)
	return s
}

func list(v any, path ...string) []any {
	l, _ := lookup(v, path...).([]any)
	return l
}

func stringMap(v any, path ...string) map[string]string {
	m := asMap(lookup(v, path...))
	out := make(map[string]string, len(m))
	for k, val := range m {
		s, _ := val.(string)
		out[k] = s
	}
	return out
}

func selects(selector, labels map[string]string) bool {
	if len(selector) == 0 {
		return false
	}
	for k, v := range selector {
		if labels[k] != v {
			return false
		}
	}
	return true
}

func gcSelectorLabels() map[string]string {
	return map[string]string{
		"app.kubernetes.io/name":     "opentams-gc",
		"app.kubernetes.io/instance": releaseName,
	}
}

func gcLabels() map[string]string {
	l := gcSelectorLabels()
	l["helm.sh/chart"] = chartLabel
	l["app.kubernetes.io/version"] = appVersion
	l["app.kubernetes.io/managed-by"] = "Helm"
	return l
}

func assertLabels(t *testing.T, what string, got, want map[string]string) {
	t.Helper()
	if len(got) != len(want) {
		t.Errorf("%s labels = %v, want %v", what, got, want)
		return
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s labels = %v, want %v", what, got, want)
			return
		}
	}
}

func gcContainer(t *testing.T, deployment manifest) any {
	t.Helper()
	containers := list(deployment, "spec", "template", "spec", "containers")
	if len(containers) != 1 {
		t.Fatalf("GC Deployment has %d containers, want 1", len(containers))
	}
	return containers[0]
}

func envValues(container any) map[string]string {
	out := map[string]string{}
	for _, e := range list(container, "env") {
		if v, ok := lookup(e, "value").(string); ok {
			out[str(e, "name")] = v
		}
	}
	return out
}

func isGCObject(d manifest) bool {
	return strings.HasSuffix(str(d, "metadata", "name"), "-gc")
}

// TC-GC-180: Default render
func TestGCDefaultRender(t *testing.T) {
	docs := render(t)
	deployment := find(t, docs, "Deployment", gcFullname)
	container := gcContainer(t, deployment)

	args := list(container, "args")
	if len(args) != 1 || args[0] != "gc" {
		t.Errorf("args = %v, want [gc]", args)
	}
	if got := str(container, "livenessProbe", "httpGet", "path"); got != "/healthz" {
		t.Errorf("liveness path = %q, want /healthz", got)
	}
	if got := str(container, "readinessProbe", "httpGet", "path"); got != "/readyz" {
		t.Errorf("readiness path = %q, want /readyz", got)
	}
	if lookup(container, "startupProbe") != nil {
		t.Error("GC container has a startup probe, want none")
	}

	env := envValues(container)
	for name, want := range map[string]string{
		"GC_POLL_INTERVAL":    "15m",
		"GC_BATCH_SIZE":       "1000",
		"GC_ALLOCATION_GRACE": "5m",
		"DB_HOST":             "postgres.default.svc",
	} {
		if env[name] != want {
			t.Errorf("env %s = %q, want %q", name, env[name], want)
		}
	}

	assertLabels(t, "GC Deployment metadata", stringMap(deployment, "metadata", "labels"), gcLabels())
	assertLabels(t, "GC Deployment selector", stringMap(deployment, "spec", "selector", "matchLabels"), gcSelectorLabels())
	podLabels := stringMap(deployment, "spec", "template", "metadata", "labels")
	assertLabels(t, "GC pod", podLabels, gcSelectorLabels())

	for _, d := range docs {
		if !isGCObject(d) {
			continue
		}
		if got := stringMap(d, "metadata", "labels")["app.kubernetes.io/name"]; got == "opentams" {
			t.Errorf("%s %s has label app.kubernetes.io/name: opentams", d["kind"], str(d, "metadata", "name"))
		}
	}

	apiService := find(t, docs, "Service", fullname)
	if selects(stringMap(apiService, "spec", "selector"), podLabels) {
		t.Errorf("API Service selector %v matches the GC pod labels %v", stringMap(apiService, "spec", "selector"), podLabels)
	}

	gcService := find(t, docs, "Service", gcFullname)
	assertLabels(t, "GC Service metadata", stringMap(gcService, "metadata", "labels"), gcLabels())
	if !selects(stringMap(gcService, "spec", "selector"), podLabels) {
		t.Errorf("GC Service selector %v does not match the GC pod labels %v", stringMap(gcService, "spec", "selector"), podLabels)
	}
	ports := list(gcService, "spec", "ports")
	if len(ports) != 1 || str(ports[0], "name") != "http" ||
		lookup(ports[0], "port") != 8080 || lookup(ports[0], "targetPort") != 8080 {
		t.Errorf("GC Service ports = %v, want one port http 8080 -> 8080", ports)
	}
}

// TC-GC-181: Disabled
func TestGCDisabled(t *testing.T) {
	docs := render(t,
		"gc.enabled=false",
		"serviceMonitor.enabled=true",
		"networkPolicy.enabled=true",
		"networkPolicy.monitoringNamespaceSelector.matchLabels.team=monitoring",
	)
	for _, d := range docs {
		if isGCObject(d) {
			t.Errorf("gc.enabled=false renders %s %s", d["kind"], str(d, "metadata", "name"))
		}
	}
}

// TC-GC-182: ServiceMonitor
func TestGCServiceMonitor(t *testing.T) {
	docs := render(t, "serviceMonitor.enabled=true", "serviceMonitor.labels.release=prometheus")
	monitor := find(t, docs, "ServiceMonitor", gcFullname)
	gcService := find(t, docs, "Service", gcFullname)

	wantLabels := gcLabels()
	wantLabels["release"] = "prometheus"
	assertLabels(t, "GC ServiceMonitor metadata", stringMap(monitor, "metadata", "labels"), wantLabels)

	if !selects(stringMap(monitor, "spec", "selector", "matchLabels"), stringMap(gcService, "metadata", "labels")) {
		t.Errorf("GC ServiceMonitor selector does not match the GC Service labels")
	}
	endpoints := list(monitor, "spec", "endpoints")
	if len(endpoints) != 1 {
		t.Fatalf("GC ServiceMonitor has %d endpoints, want 1", len(endpoints))
	}
	ep := endpoints[0]
	if str(ep, "port") != "http" || str(ep, "path") != "/metrics" ||
		str(ep, "interval") != "30s" || str(ep, "scrapeTimeout") != "10s" {
		t.Errorf("GC ServiceMonitor endpoint = %v, want port http, path /metrics, interval 30s, scrapeTimeout 10s", ep)
	}
}

// TC-GC-183: Schema
func TestGCValuesSchema(t *testing.T) {
	for _, set := range []string{"gc.batchSize=1001", "gc.batchSize=0", "gc.replicaCount=-1", "gc.enabled=maybe"} {
		t.Run(set+" rejected", func(t *testing.T) {
			if err := lint(t, set); err == nil {
				t.Errorf("helm lint --set %s gives no error", set)
			}
		})
	}
	for _, set := range []string{"gc.batchSize=1000", "gc.batchSize=1", "gc.replicaCount=0"} {
		t.Run(set+" accepted", func(t *testing.T) {
			if err := lint(t, set); err != nil {
				t.Errorf("helm lint --set %s: %v", set, err)
			}
		})
	}
}

// TC-GC-184: The API ServiceMonitor does not select GC objects
func TestGCServiceMonitorIsolation(t *testing.T) {
	docs := render(t, "serviceMonitor.enabled=true")
	apiMonitor := stringMap(find(t, docs, "ServiceMonitor", fullname), "spec", "selector", "matchLabels")
	gcMonitor := stringMap(find(t, docs, "ServiceMonitor", gcFullname), "spec", "selector", "matchLabels")
	apiService := stringMap(find(t, docs, "Service", fullname), "metadata", "labels")
	gcService := stringMap(find(t, docs, "Service", gcFullname), "metadata", "labels")

	if selects(apiMonitor, gcService) {
		t.Errorf("API ServiceMonitor selector %v matches the GC Service labels %v", apiMonitor, gcService)
	}
	if !selects(gcMonitor, gcService) {
		t.Errorf("GC ServiceMonitor selector %v does not match the GC Service labels %v", gcMonitor, gcService)
	}
	if selects(gcMonitor, apiService) {
		t.Errorf("GC ServiceMonitor selector %v matches the API Service labels %v", gcMonitor, apiService)
	}
}

// TC-GC-185: Scrape annotations by default
func TestGCServiceScrapeAnnotations(t *testing.T) {
	t.Run("default", func(t *testing.T) {
		annotations := stringMap(find(t, render(t), "Service", gcFullname), "metadata", "annotations")
		for k, want := range map[string]string{
			"prometheus.io/scrape": "true",
			"prometheus.io/port":   "8080",
			"prometheus.io/path":   "/metrics",
		} {
			if annotations[k] != want {
				t.Errorf("annotation %s = %q, want %q", k, annotations[k], want)
			}
		}
	})
	t.Run("serviceMonitor enabled", func(t *testing.T) {
		annotations := stringMap(find(t, render(t, "serviceMonitor.enabled=true"), "Service", gcFullname), "metadata", "annotations")
		for k := range annotations {
			if strings.HasPrefix(k, "prometheus.io/") {
				t.Errorf("GC Service has annotation %s with serviceMonitor.enabled=true", k)
			}
		}
	})
}

// TC-GC-186: TLS does not reach the GC pod
func TestGCDeploymentWithoutTLS(t *testing.T) {
	docs := render(t, "server.tls.enabled=true", "server.tls.existingSecret=tls")

	apiVolumes := list(find(t, docs, "Deployment", fullname), "spec", "template", "spec", "volumes")
	if !slices.ContainsFunc(apiVolumes, func(v any) bool { return str(v, "secret", "secretName") == "tls" }) {
		t.Fatal("API Deployment has no TLS volume: the TLS values do not take effect")
	}

	deployment := find(t, docs, "Deployment", gcFullname)
	for _, v := range list(deployment, "spec", "template", "spec", "volumes") {
		if str(v, "name") == "tls" || str(v, "secret", "secretName") == "tls" {
			t.Errorf("GC Deployment has TLS volume %v", v)
		}
	}
	container := gcContainer(t, deployment)
	for _, m := range list(container, "volumeMounts") {
		if str(m, "name") == "tls" || strings.HasPrefix(str(m, "mountPath"), "/etc/opentams/tls") {
			t.Errorf("GC container has TLS volume mount %v", m)
		}
	}
	for _, probe := range []string{"livenessProbe", "readinessProbe"} {
		if scheme := str(container, probe, "httpGet", "scheme"); scheme == "HTTPS" {
			t.Errorf("%s scheme = HTTPS, want HTTP", probe)
		}
	}
}

// Logic model section 12.3, gc-networkpolicy.yaml.
func TestGCNetworkPolicy(t *testing.T) {
	t.Run("monitoring namespace only", func(t *testing.T) {
		docs := render(t,
			"networkPolicy.enabled=true",
			"networkPolicy.ingressNamespaceSelector.matchLabels.team=ingress",
			"networkPolicy.monitoringNamespaceSelector.matchLabels.team=monitoring",
		)
		policy := find(t, docs, "NetworkPolicy", gcFullname)
		assertLabels(t, "GC NetworkPolicy metadata", stringMap(policy, "metadata", "labels"), gcLabels())
		assertLabels(t, "GC NetworkPolicy pod selector", stringMap(policy, "spec", "podSelector", "matchLabels"), gcSelectorLabels())

		ingress := list(policy, "spec", "ingress")
		if len(ingress) != 1 {
			t.Fatalf("GC NetworkPolicy has %d ingress rules, want 1", len(ingress))
		}
		from := list(ingress[0], "from")
		if len(from) != 1 || stringMap(from[0], "namespaceSelector", "matchLabels")["team"] != "monitoring" {
			t.Errorf("GC NetworkPolicy from = %v, want only the monitoring namespace", from)
		}
		ports := list(ingress[0], "ports")
		if len(ports) != 1 || lookup(ports[0], "port") != 8080 {
			t.Errorf("GC NetworkPolicy ports = %v, want 8080", ports)
		}
	})
	t.Run("no monitoring namespace denies all ingress", func(t *testing.T) {
		docs := render(t,
			"networkPolicy.enabled=true",
			"networkPolicy.ingressNamespaceSelector.matchLabels.team=ingress",
		)
		policy := find(t, docs, "NetworkPolicy", gcFullname)
		if ingress := list(policy, "spec", "ingress"); len(ingress) != 0 {
			t.Errorf("GC NetworkPolicy ingress = %v, want no rule", ingress)
		}
	})
}

const (
	notesWarning        = "NetworkPolicy blocks Prometheus from the API and GC pods. Set\nnetworkPolicy.monitoringNamespaceSelector to scrape metrics."
	notesWarningAPIOnly = "NetworkPolicy blocks Prometheus from the API pods. Set\nnetworkPolicy.monitoringNamespaceSelector to scrape metrics."
)

// renderNotes renders templates/NOTES.txt without a cluster. helm template
// skips NOTES.txt, so a copy of the chart wraps it in a named template and
// renders it as the value of a YAML document.
func renderNotes(t *testing.T, setArgs ...string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.CopyFS(dir, os.DirFS(chartDir)); err != nil {
		t.Fatalf("copy chart: %v", err)
	}
	notes, err := os.ReadFile(filepath.Join(dir, "templates", "NOTES.txt"))
	if err != nil {
		t.Fatalf("read NOTES.txt: %v", err)
	}
	wrapped := `{{ define "test.notes" }}` + string(notes) + `{{ end }}`
	if err := os.WriteFile(filepath.Join(dir, "templates", "_test_notes.tpl"), []byte(wrapped), 0o600); err != nil {
		t.Fatalf("write notes template: %v", err)
	}
	doc := "kind: TestNotes\nnotes: {{ include \"test.notes\" . | toJson }}\n"
	if err := os.WriteFile(filepath.Join(dir, "templates", "test-notes.yaml"), []byte(doc), 0o600); err != nil {
		t.Fatalf("write notes document: %v", err)
	}

	helm := requireHelm(t)
	args := []string{"template", releaseName, dir, "--values", filepath.Join(dir, defaultValues), "--show-only", "templates/test-notes.yaml"}
	for _, a := range setArgs {
		args = append(args, "--set", a)
	}
	cmd := exec.CommandContext(t.Context(), helm, args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("helm %s: %v\n%s", strings.Join(args, " "), err, stderr.String())
	}
	var rendered struct {
		Notes string `yaml:"notes"`
	}
	if err := yaml.Unmarshal(out, &rendered); err != nil {
		t.Fatalf("decode rendered notes: %v", err)
	}
	if rendered.Notes == "" {
		t.Fatal("rendered notes are empty")
	}
	return rendered.Notes
}

func TestNotesNetworkPolicyMonitoringWarning(t *testing.T) {
	tests := []struct {
		name        string
		set         []string
		wantWarning bool
	}{
		{
			name:        "only the ingress namespace selector is set",
			set:         []string{"networkPolicy.enabled=true", "networkPolicy.ingressNamespaceSelector.matchLabels.team=ingress"},
			wantWarning: true,
		},
		{
			name:        "the monitoring namespace selector is set",
			set:         []string{"networkPolicy.enabled=true", "networkPolicy.monitoringNamespaceSelector.matchLabels.team=monitoring"},
			wantWarning: false,
		},
		{
			name:        "the NetworkPolicy is disabled",
			set:         []string{"networkPolicy.enabled=false"},
			wantWarning: false,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			notes := renderNotes(t, tc.set...)
			if got := strings.Contains(notes, notesWarning); got != tc.wantWarning {
				t.Errorf("NOTES contains the monitoring warning = %v, want %v\n%s", got, tc.wantWarning, notes)
			}
		})
	}
}

func TestNotesNetworkPolicyMonitoringWarningWithoutGC(t *testing.T) {
	notes := renderNotes(t,
		"gc.enabled=false",
		"networkPolicy.enabled=true",
		"networkPolicy.ingressNamespaceSelector.matchLabels.team=ingress",
	)
	if !strings.Contains(notes, notesWarningAPIOnly) {
		t.Errorf("NOTES has no API-only monitoring warning\n%s", notes)
	}
	if strings.Contains(notes, "API and GC pods") {
		t.Errorf("NOTES names the GC pods, but gc.enabled is false\n%s", notes)
	}
}

func TestGCDefaultResources(t *testing.T) {
	docs := render(t)
	container := gcContainer(t, find(t, docs, "Deployment", gcFullname))
	want := map[string]map[string]string{
		"requests": {"cpu": "100m", "memory": "128Mi"},
		"limits":   {"cpu": "500m", "memory": "256Mi"},
	}
	for kind, values := range want {
		got := stringMap(container, "resources", kind)
		for name, value := range values {
			if got[name] != value {
				t.Errorf("GC container resources.%s.%s = %q, want %q", kind, name, got[name], value)
			}
		}
	}
}

func twoIssuers() []string {
	return []string{
		"auth.internal.issuers[0].name=cluster-a",
		"auth.internal.issuers[0].issuerURL=https://a.example.com",
		"auth.internal.issuers[0].audience=opentams",
		"auth.internal.issuers[0].allowedSubjects[0]=svc-a",
		"auth.internal.issuers[1].name=cluster-b",
		"auth.internal.issuers[1].issuerURL=https://b.example.com",
		"auth.internal.issuers[1].audience=opentams",
		"auth.internal.issuers[1].allowedSubjects[0]=svc-b",
		"auth.internal.issuers[1].allowedSubjects[1]=svc-c",
	}
}

func withSets(base []string, extra ...string) []string {
	return append(slices.Clone(base), extra...)
}

func oneIssuer(name, issuerURL, audience string) []string {
	return []string{
		"auth.internal.issuers[0].name=" + name,
		"auth.internal.issuers[0].issuerURL=" + issuerURL,
		"auth.internal.issuers[0].audience=" + audience,
		"auth.internal.issuers[0].allowedSubjects[0]=svc-a",
	}
}

func renderErr(t *testing.T, setArgs ...string) error {
	t.Helper()
	helm := requireHelm(t)
	args := []string{"template", releaseName, chartDir, "--values", defaultValues}
	for _, s := range setArgs {
		args = append(args, "--set", s)
	}
	out, err := exec.CommandContext(t.Context(), helm, args...).CombinedOutput()
	if err != nil {
		return errors.New(string(out))
	}
	return nil
}

func serveContainer(t *testing.T, docs []manifest) any {
	t.Helper()
	containers := list(find(t, docs, "Deployment", fullname), "spec", "template", "spec", "containers")
	if len(containers) != 1 {
		t.Fatalf("serve Deployment has %d containers, want 1", len(containers))
	}
	return containers[0]
}

func hasVolume(deployment manifest, name string) bool {
	return slices.ContainsFunc(list(deployment, "spec", "template", "spec", "volumes"), func(v any) bool {
		return str(v, "name") == name
	})
}

func podAnnotations(deployment manifest) map[string]string {
	return stringMap(deployment, "spec", "template", "metadata", "annotations")
}

func migrateDeploymentLike(docs []manifest) []manifest {
	var out []manifest
	for _, d := range docs {
		if d["kind"] == "Deployment" || d["kind"] == "Job" {
			out = append(out, d)
		}
	}
	return out
}

// podSpecOf returns the pod template spec of a Deployment or Job.
func podSpecOf(d manifest) any {
	return lookup(d, "spec", "template", "spec")
}

func authConfigMapEntries(t *testing.T, docs []manifest) []any {
	t.Helper()
	cm := find(t, docs, "ConfigMap", fullname+"-auth")
	var file struct {
		Internal []any `yaml:"internal"`
	}
	if err := yaml.Unmarshal([]byte(str(cm, "data", "issuers.yaml")), &file); err != nil {
		t.Fatalf("decode issuers.yaml: %v", err)
	}
	return file.Internal
}

// TC-MIA-170: The default render has no internal authentication objects
func Test_TC_MIA_170_DefaultRenderHasNoInternalAuth(t *testing.T) {
	docs := render(t)
	for _, d := range docs {
		if d["kind"] == "ConfigMap" && str(d, "metadata", "name") == fullname+"-auth" {
			t.Errorf("default render has ConfigMap %s", fullname+"-auth")
		}
	}
	for _, d := range migrateDeploymentLike(docs) {
		name := str(d, "metadata", "name")
		for _, c := range list(podSpecOf(d), "containers") {
			for _, e := range list(c, "env") {
				n := str(e, "name")
				if n == "AUTH_ISSUERS_FILE" || strings.HasPrefix(n, "AUTH_INTERNAL_") {
					t.Errorf("%s has env %s", name, n)
				}
			}
		}
		if hasVolume(d, "auth") {
			t.Errorf("%s has volume auth", name)
		}
		if _, ok := stringMap(d, "spec", "template", "metadata", "annotations")["checksum/auth"]; ok {
			t.Errorf("%s has annotation checksum/auth", name)
		}
	}
}

// TC-MIA-171: The ConfigMap holds the list
func Test_TC_MIA_171_ConfigMapHoldsList(t *testing.T) {
	got := authConfigMapEntries(t, render(t, twoIssuers()...))
	want := []any{
		map[string]any{
			"name": "cluster-a", "issuerURL": "https://a.example.com", "audience": "opentams",
			"allowedSubjects": []any{"svc-a"},
		},
		map[string]any{
			"name": "cluster-b", "issuerURL": "https://b.example.com", "audience": "opentams",
			"allowedSubjects": []any{"svc-b", "svc-c"},
		},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("issuers.yaml internal = %v, want %v", got, want)
	}
}

// TC-MIA-173: Only the serve Deployment mounts the file
func Test_TC_MIA_173_OnlyServeMountsFile(t *testing.T) {
	docs := render(t, twoIssuers()...)
	serve := find(t, docs, "Deployment", fullname)
	container := serveContainer(t, docs)
	if got := envValues(container)["AUTH_ISSUERS_FILE"]; got != "/etc/opentams/auth/issuers.yaml" {
		t.Errorf("AUTH_ISSUERS_FILE = %q", got)
	}
	var authVolume any
	for _, v := range list(serve, "spec", "template", "spec", "volumes") {
		if str(v, "name") == "auth" {
			authVolume = v
		}
	}
	if str(authVolume, "configMap", "name") != fullname+"-auth" {
		t.Errorf("volume auth = %v, want ConfigMap %s-auth", authVolume, fullname)
	}
	var mount any
	for _, m := range list(container, "volumeMounts") {
		if str(m, "mountPath") == "/etc/opentams/auth" {
			mount = m
		}
	}
	if mount == nil || lookup(mount, "readOnly") != true || str(mount, "name") != "auth" {
		t.Errorf("auth mount = %v, want read-only mount of auth at /etc/opentams/auth", mount)
	}

	for _, d := range migrateDeploymentLike(docs) {
		name := str(d, "metadata", "name")
		if name == fullname {
			continue
		}
		for _, c := range list(podSpecOf(d), "containers") {
			if _, ok := envValues(c)["AUTH_ISSUERS_FILE"]; ok {
				t.Errorf("%s has AUTH_ISSUERS_FILE", name)
			}
			for _, m := range list(c, "volumeMounts") {
				if str(m, "name") == "auth" {
					t.Errorf("%s mounts auth", name)
				}
			}
		}
		if hasVolume(d, "auth") {
			t.Errorf("%s has volume auth", name)
		}
	}
}

// TC-MIA-174: The checksum changes with the list
func Test_TC_MIA_174_ChecksumChangesWithList(t *testing.T) {
	sum := func(docs []manifest) string {
		return podAnnotations(find(t, docs, "Deployment", fullname))["checksum/auth"]
	}
	one := sum(render(t, twoIssuers()...))
	two := sum(render(t, withSets(twoIssuers(), "auth.internal.issuers[1].allowedSubjects[2]=svc-d")...))
	three := sum(render(t, twoIssuers()...))
	if !regexp.MustCompile(`^[0-9a-f]{64}$`).MatchString(one) {
		t.Errorf("checksum/auth = %q, want 64 hex characters", one)
	}
	if one == two {
		t.Error("checksum/auth is equal after the list changed")
	}
	if one != three {
		t.Errorf("checksum/auth differs for equal lists: %q and %q", one, three)
	}
	docs := render(t, twoIssuers()...)
	if _, ok := podAnnotations(find(t, docs, "Deployment", gcFullname))["checksum/auth"]; ok {
		t.Error("gc pod template has checksum/auth")
	}
}

// TC-MIA-175: podAnnotations stay
func Test_TC_MIA_175_PodAnnotationsStay(t *testing.T) {
	t.Run("with issuers", func(t *testing.T) {
		got := podAnnotations(find(t, render(t, withSets(twoIssuers(), "podAnnotations.foo=bar")...), "Deployment", fullname))
		if got["foo"] != "bar" || got["checksum/auth"] == "" {
			t.Errorf("annotations = %v, want foo and checksum/auth", got)
		}
	})
	t.Run("without issuers", func(t *testing.T) {
		got := podAnnotations(find(t, render(t, "podAnnotations.foo=bar"), "Deployment", fullname))
		if len(got) != 1 || got["foo"] != "bar" {
			t.Errorf("annotations = %v, want only foo", got)
		}
	})
}

// TC-MIA-176: The schema refuses bad entries
func Test_TC_MIA_176_SchemaRefusesBadEntries(t *testing.T) {
	bad := map[string][]string{
		"no name": {
			"auth.internal.issuers[0].issuerURL=https://a.example.com",
			"auth.internal.issuers[0].audience=opentams",
			"auth.internal.issuers[0].allowedSubjects[0]=svc-a",
		},
		"name Cluster_A": oneIssuer("Cluster_A", "https://a.example.com", "opentams"),
		"extra key":      withSets(oneIssuer("a", "https://a.example.com", "opentams"), "auth.internal.issuers[0].audiences[0]=x"),
		"no allowedSubjects": {
			"auth.internal.issuers[0].name=a",
			"auth.internal.issuers[0].issuerURL=https://a.example.com",
			"auth.internal.issuers[0].audience=opentams",
		},
		"empty subject":   withSets(oneIssuer("a", "https://a.example.com", "opentams"), "auth.internal.issuers[0].allowedSubjects[0]="),
		"empty audience":  oneIssuer("a", "https://a.example.com", ""),
		"empty issuerURL": oneIssuer("a", "", "opentams"),
	}
	for name, set := range bad {
		t.Run(name, func(t *testing.T) {
			if err := lint(t, set...); err == nil {
				t.Errorf("helm lint accepts %v", set)
			}
		})
	}
	t.Run("two issuers", func(t *testing.T) {
		if err := lint(t, twoIssuers()...); err != nil {
			t.Errorf("helm lint: %v", err)
		}
	})
}

// TC-MIA-177: Old keys do not stop the render
func Test_TC_MIA_177_OldKeysDoNotStopRender(t *testing.T) {
	set := []string{"auth.internal.enabled=true", "auth.internal.issuerURL=https://x"}
	if err := lint(t, set...); err != nil {
		t.Fatalf("helm lint: %v", err)
	}
	docs := render(t, set...)
	for _, d := range docs {
		if d["kind"] == "ConfigMap" && str(d, "metadata", "name") == fullname+"-auth" {
			t.Error("render has ConfigMap -auth")
		}
	}
	for _, d := range migrateDeploymentLike(docs) {
		for _, c := range list(podSpecOf(d), "containers") {
			for name := range envValues(c) {
				if strings.HasPrefix(name, "AUTH_INTERNAL_") {
					t.Errorf("%s has env %s", str(d, "metadata", "name"), name)
				}
			}
		}
	}
}

// TC-MIA-178: The templates refuse the rules across entries
func Test_TC_MIA_178_TemplatesRefuseCrossEntryRules(t *testing.T) {
	external := []string{"auth.external.issuerURL=https://e.example.com", "auth.external.audience=ext"}
	second := func(name, issuerURL string) []string {
		return []string{
			"auth.internal.issuers[1].name=" + name,
			"auth.internal.issuers[1].issuerURL=" + issuerURL,
			"auth.internal.issuers[1].audience=opentams",
			"auth.internal.issuers[1].allowedSubjects[0]=svc-b",
		}
	}
	const badURL = `auth.internal.issuers[0]: issuerURL must be an absolute http or https URL with no query or fragment, got "%s"`
	refused := []struct {
		name string
		set  []string
		want string
	}{
		{"duplicate name", withSets(oneIssuer("a", "https://a.example.com", "opentams"), second("a", "https://b.example.com")...),
			`auth.internal.issuers[1]: name "a" duplicates issuers[0]`},
		{"duplicate issuerURL", withSets(oneIssuer("a", "https://a.example.com", "opentams"), second("b", "https://a.example.com")...),
			`auth.internal.issuers[1]: issuerURL duplicates issuers[0]`},
		{"name external", oneIssuer("external", "https://a.example.com", "opentams"),
			`auth.internal.issuers[0]: name "external" is reserved for the external issuer`},
		{"same pair as external", oneIssuer("a", "https://e.example.com", "ext"),
			`auth.internal.issuers[0]: issuerURL and audience must not equal auth.external.issuerURL and auth.external.audience`},
	}
	for _, u := range []string{"ftp://x", "https://", "/path", "https://x/y?a=1", "https://x/y?", "https://x/y#f"} {
		refused = append(refused, struct {
			name string
			set  []string
			want string
		}{"issuerURL " + u, oneIssuer("a", u, "opentams"), strings.Replace(badURL, "%s", u, 1)})
	}
	for _, u := range []string{"://x", "https://a b"} {
		refused = append(refused, struct {
			name string
			set  []string
			want string
		}{"issuerURL " + u, oneIssuer("a", u, "opentams"), "unable to parse url:"})
	}
	const notCanonical = `auth.internal.issuers[0]: issuerURL must have a lowercase scheme and only RFC 3986 URL characters, got "%s"`
	for _, u := range []string{"HTTPS://x.example.com", "Https://x.example.com", "https://x/a b", "https://x/é", "https://x/a<b", "https://x/a|b"} {
		refused = append(refused, struct {
			name string
			set  []string
			want string
		}{"issuerURL " + u, oneIssuer("a", u, "opentams"), strings.Replace(notCanonical, "%s", u, 1)})
	}
	for _, tc := range refused {
		set := append(slices.Clone(external), tc.set...)
		t.Run(tc.name, func(t *testing.T) {
			err := renderErr(t, set...)
			if err == nil {
				t.Errorf("render accepts %v", set)
			} else if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("render error = %q, want it to contain %q", err, tc.want)
			}
			// helm lint reports a template fail as an INFO line and exits 0.
			out, _ := lintOutput(t, "", set...)
			if !strings.Contains(out, tc.want) {
				t.Errorf("lint output = %q, want it to contain %q", out, tc.want)
			}
		})
	}

	accepted := []struct {
		name string
		set  []string
	}{
		{"same issuerURL, other audience", append(slices.Clone(external), oneIssuer("a", "https://e.example.com", "other")...)},
		{"trailing slash is a different URL", withSets(oneIssuer("a", "https://a.example.com", "opentams"), second("b", "https://a.example.com/")...)},
		{"development without external", append([]string{"app.env=development", "auth.external.issuerURL=", "auth.external.audience="},
			oneIssuer("a", "https://e.example.com", "ext")...)},
	}
	for _, u := range []string{"https://x/%41", "https://x/%7Euser", "https://x/a!b", "https://x/(a)", "https://IDP.example.com/id/ABC"} {
		accepted = append(accepted, struct {
			name string
			set  []string
		}{"issuerURL " + u, append(slices.Clone(external), oneIssuer("a", u, "opentams")...)})
	}
	for _, tc := range accepted {
		t.Run("control "+tc.name, func(t *testing.T) {
			if err := renderErr(t, tc.set...); err != nil {
				t.Errorf("render: %v", err)
			}
			if err := lint(t, tc.set...); err != nil {
				t.Errorf("lint: %v", err)
			}
		})
	}

	helpers, err := os.ReadFile("templates/_helpers.tpl")
	if err != nil {
		t.Fatalf("read _helpers.tpl: %v", err)
	}
	if strings.Contains(string(helpers), "auth.internal.enabled") {
		t.Error("_helpers.tpl contains auth.internal.enabled")
	}
}

// TC-MIA-179: Notes, example, and CI values
func Test_TC_MIA_179_NotesExampleAndCIValues(t *testing.T) {
	t.Run("notes", func(t *testing.T) {
		notes := renderNotes(t, twoIssuers()...)
		for _, want := range []string{"cluster-a: https://a.example.com", "cluster-b: https://b.example.com"} {
			if !strings.Contains(notes, want) {
				t.Errorf("NOTES lack %q\n%s", want, notes)
			}
		}
	})
	t.Run("ci full values", func(t *testing.T) {
		if err := lintValues(t, "ci/full-values.yaml"); err != nil {
			t.Errorf("helm lint with ci/full-values.yaml: %v", err)
		}
		raw, err := os.ReadFile("ci/full-values.yaml")
		if err != nil {
			t.Fatal(err)
		}
		var values struct {
			Auth struct {
				Internal struct {
					Issuers []any `yaml:"issuers"`
				} `yaml:"internal"`
			} `yaml:"auth"`
		}
		if err := yaml.Unmarshal(raw, &values); err != nil {
			t.Fatal(err)
		}
		if n := len(values.Auth.Internal.Issuers); n != 2 {
			t.Errorf("ci/full-values.yaml has %d internal issuers, want 2", n)
		}
	})
	t.Run("example", func(t *testing.T) {
		raw, err := os.ReadFile("examples/internal-client.yaml")
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(raw), "auth.internal.issuers") {
			t.Error("example lacks auth.internal.issuers")
		}
		if strings.Contains(string(raw), "auth.internal.enabled") {
			t.Error("example contains auth.internal.enabled")
		}
	})
}

// setServeEnv sets the minimum serve environment (as F6) with an external issuer.
func setServeEnv(t *testing.T, externalURL, externalAudience, issuersFile string) {
	t.Helper()
	for k, v := range map[string]string{
		"APP_ENV":                  "production",
		"DB_HOST":                  "db.example.com",
		"DB_NAME":                  "opentams",
		"DB_USER":                  "opentams",
		"DB_PASSWORD":              "s3cr3t",
		"OBJECT_STORE_BUCKET":      "my-bucket",
		"OBJECT_STORE_REGION":      "us-east-1",
		"STORAGE_BACKEND_PROVIDER": "aws",
		"AUTH_EXTERNAL_ISSUER_URL": externalURL,
		"AUTH_EXTERNAL_AUDIENCE":   externalAudience,
		"AUTH_ISSUERS_FILE":        issuersFile,
	} {
		t.Setenv(k, v)
	}
}

func writeIssuersYAML(t *testing.T, entries []any) string {
	t.Helper()
	data, err := yaml.Marshal(map[string]any{"internal": entries})
	if err != nil {
		t.Fatalf("marshal issuers: %v", err)
	}
	path := filepath.Join(t.TempDir(), "issuers.yaml")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatalf("write issuers file: %v", err)
	}
	return path
}

// TC-MIA-172: The rendered file passes the application loader
func Test_TC_MIA_172_RenderedFilePassesApplicationLoader(t *testing.T) {
	entries := authConfigMapEntries(t, render(t, twoIssuers()...))
	setServeEnv(t, "https://e.example.com", "ext", writeIssuersYAML(t, entries))

	cfg, err := config.Load(config.ProcessServe)
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	want := []config.InternalIssuer{
		{Name: "cluster-a", IssuerURL: "https://a.example.com", Audience: "opentams", AllowedSubjects: []string{"svc-a"}},
		{Name: "cluster-b", IssuerURL: "https://b.example.com", Audience: "opentams", AllowedSubjects: []string{"svc-b", "svc-c"}},
	}
	if !reflect.DeepEqual(cfg.AuthInternalIssuers, want) {
		t.Errorf("AuthInternalIssuers = %v, want %v", cfg.AuthInternalIssuers, want)
	}
}

// TC-MIA-180: The chart and the application agree
func Test_TC_MIA_180_ChartAndApplicationAgree(t *testing.T) {
	const extURL, extAud = "https://e.example.com", "ext"
	external := []string{"auth.external.issuerURL=" + extURL, "auth.external.audience=" + extAud}
	entry := func(name, issuerURL, audience string) map[string]any {
		return map[string]any{"name": name, "issuerURL": issuerURL, "audience": audience, "allowedSubjects": []any{"svc-a"}}
	}
	loadApp := func(t *testing.T, entries ...any) error {
		t.Helper()
		setServeEnv(t, extURL, extAud, writeIssuersYAML(t, entries))
		_, err := config.Load(config.ProcessServe)
		return err
	}

	refused := []struct {
		name    string
		set     []string
		entries []any
	}{
		{"duplicate name", withSets(oneIssuer("a", "https://a.example.com", "opentams"),
			"auth.internal.issuers[1].name=a", "auth.internal.issuers[1].issuerURL=https://b.example.com",
			"auth.internal.issuers[1].audience=opentams", "auth.internal.issuers[1].allowedSubjects[0]=svc-b"),
			[]any{entry("a", "https://a.example.com", "opentams"), entry("a", "https://b.example.com", "opentams")}},
		{"duplicate issuerURL", withSets(oneIssuer("a", "https://a.example.com", "opentams"),
			"auth.internal.issuers[1].name=b", "auth.internal.issuers[1].issuerURL=https://a.example.com",
			"auth.internal.issuers[1].audience=opentams", "auth.internal.issuers[1].allowedSubjects[0]=svc-b"),
			[]any{entry("a", "https://a.example.com", "opentams"), entry("b", "https://a.example.com", "opentams")}},
		{"same pair as external", oneIssuer("a", extURL, extAud), []any{entry("a", extURL, extAud)}},
	}
	for _, u := range []string{"ftp://x", "https://", "/path", "https://x/y?a=1", "https://x/y?", "https://x/y#f", "://x", "https://a b",
		"HTTPS://x.example.com", "https://x/a b", "https://x/é", "https://x/a<b"} {
		refused = append(refused, struct {
			name    string
			set     []string
			entries []any
		}{"issuerURL " + u, oneIssuer("a", u, "opentams"), []any{entry("a", u, "opentams")}})
	}
	for _, tc := range refused {
		t.Run("refused "+tc.name, func(t *testing.T) {
			if err := renderErr(t, append(slices.Clone(external), tc.set...)...); err == nil {
				t.Error("chart accepts")
			}
			if err := loadApp(t, tc.entries...); err == nil {
				t.Error("application accepts")
			}
		})
	}

	t.Run("refused name external", func(t *testing.T) {
		if err := renderErr(t, append(slices.Clone(external), oneIssuer("external", "https://a.example.com", "opentams")...)...); err == nil {
			t.Error("chart accepts")
		}
		if err := loadApp(t, entry("external", "https://a.example.com", "opentams")); err != nil {
			t.Fatalf("config.Load: %v", err)
		}
		extU, _ := url.Parse(extURL)
		aU, _ := url.Parse("https://a.example.com")
		_, err := jwtauth.New(time.Minute,
			jwtauth.IssuerConfig{Name: "external", IssuerURL: extU, Audience: []string{extAud}},
			jwtauth.IssuerConfig{Name: "external", IssuerURL: aU, Audience: []string{"opentams"}})
		if err == nil || !strings.Contains(err.Error(), `duplicate issuer name "external"`) {
			t.Errorf("jwtauth.New error = %v, want duplicate issuer name \"external\"", err)
		}
	})

	accepted := []struct {
		name    string
		set     []string
		entries []any
	}{
		{"same issuerURL, other audience", append(slices.Clone(external), oneIssuer("a", extURL, "other")...),
			[]any{entry("a", extURL, "other")}},
		{"trailing slash is a different URL", append(slices.Clone(external), withSets(oneIssuer("a", "https://a.example.com", "opentams"),
			"auth.internal.issuers[1].name=b", "auth.internal.issuers[1].issuerURL=https://a.example.com/",
			"auth.internal.issuers[1].audience=opentams", "auth.internal.issuers[1].allowedSubjects[0]=svc-b")...),
			[]any{entry("a", "https://a.example.com", "opentams"), entry("b", "https://a.example.com/", "opentams")}},
	}
	for _, u := range []string{"https://x/%41", "https://x/%7Euser", "https://x/a!b", "https://x/(a)"} {
		accepted = append(accepted, struct {
			name    string
			set     []string
			entries []any
		}{"issuerURL " + u, append(slices.Clone(external), oneIssuer("a", u, "opentams")...), []any{entry("a", u, "opentams")}})
	}
	for _, tc := range accepted {
		t.Run("control "+tc.name, func(t *testing.T) {
			if err := renderErr(t, tc.set...); err != nil {
				t.Errorf("chart refuses: %v", err)
			}
			if err := loadApp(t, tc.entries...); err != nil {
				t.Errorf("application refuses: %v", err)
			}
		})
	}

	t.Run("control development without external", func(t *testing.T) {
		set := append([]string{"app.env=development", "auth.external.issuerURL=", "auth.external.audience="},
			oneIssuer("a", extURL, extAud)...)
		if err := renderErr(t, set...); err != nil {
			t.Errorf("chart refuses: %v", err)
		}
		setServeEnv(t, "", "", writeIssuersYAML(t, []any{entry("a", extURL, extAud)}))
		t.Setenv("APP_ENV", "development")
		if _, err := config.Load(config.ProcessServe); err != nil {
			t.Errorf("application refuses: %v", err)
		}
	})

	// Go rewrites some characters of a userinfo part, and the chart does not
	// check it: the URL passes the chart and config.Load refuses it (BR-MIA-84).
	t.Run("KnownGap issuerURL with a sub-delimiter in the userinfo", func(t *testing.T) {
		const u = "https://a!b@x.example.com"
		if err := renderErr(t, append(slices.Clone(external), oneIssuer("a", u, "opentams")...)...); err != nil {
			t.Errorf("known gap closed in the chart: render now refuses: %v", err)
		}
		if err := loadApp(t, entry("a", u, "opentams")); err == nil {
			t.Error("known gap closed in the application: config.Load now accepts")
		}
	})
}
