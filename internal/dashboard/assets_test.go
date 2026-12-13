package dashboard

import (
	"encoding/json"
	"testing"
	"testing/fstest"
)

func TestPackagedMetadataAndAssetsAreVerified(t *testing.T) {
	page := []byte("<!doctype html><main>unit fixture</main>")
	index, _ := json.Marshal(map[string]any{"schemaVersion": 1, "files": map[string]string{"index.html": hash(page)}})
	d := declaration{SchemaVersion: 1, AppID: "resources", AppVersion: "0.1.0"}
	d.Dashboard.EntryRef = "dashboard/index.html"
	d.Dashboard.ArtifactDigest = "sha256:" + hash(index)
	d.Dashboard.Adapter = "wujie"
	d.Dashboard.SDKMajor = 1
	d.Dashboard.MinimumSDKVersion = "1.1.0"
	d.Dashboard.RequiredCapabilities = []string{"app.request"}
	d.Dashboard.OptionalCapabilities = []string{}
	d.Dashboard.AppAPIPolicyRef = "resources-dashboard-v1"
	d.Dashboard.KeepAlive = true
	raw, _ := json.Marshal(d)
	n := navigationDeclaration{SchemaVersion: 2, AppID: "resources", AppVersion: "0.1.0", ArtifactDigest: d.Dashboard.ArtifactDigest}
	n.Entry.EntryID = "main"
	n.Entry.Title = "资源管理"
	n.Entry.IconRef = "server"
	n.Entry.Route = "/"
	n.Entry.AccessRuleRef = "resources-read"
	n.Entry.Children = []navigationChild{
		{EntryID: "monitor", Title: "资源监控", Route: "/", AccessRuleRef: "resources-read", Order: 10},
		{EntryID: "storage", Title: "存储管理", Route: "/storage", AccessRuleRef: "resources-read", Order: 20},
		{EntryID: "tasks", Title: "任务监控", Route: "/tasks", AccessRuleRef: "resources-read", Order: 30},
		{EntryID: "leases", Title: "租约管理", Route: "/leases", AccessRuleRef: "resources-read", Order: 40},
	}
	rawNav, _ := json.Marshal(n)
	files := fstest.MapFS{"index.html": {Data: page}, "asset-index.json": {Data: index}, "dashboard-declaration.json": {Data: raw}, "navigation-declaration.json": {Data: rawNav}}
	assets, err := Load(files, "0.1.0")
	if err != nil {
		t.Fatal(err)
	}
	if string(assets.Declaration()) != string(raw) || string(assets.Index()) != string(index) || string(assets.Navigation()) != string(rawNav) {
		t.Fatal("metadata bytes changed")
	}
	if data, mime, ok := assets.File("index.html"); !ok || string(data) != string(page) || mime != "text/html; charset=utf-8" {
		t.Fatal("entry unavailable")
	}
	for _, name := range []string{"asset-index.json", "navigation-declaration.json", "../index.html", "/index.html", "assets//main.js"} {
		if _, _, ok := assets.File(name); ok {
			t.Fatal("undeclared file served")
		}
	}
	badNav := n
	badNav.ArtifactDigest = "sha256:0000000000000000000000000000000000000000000000000000000000000000"
	badNavRaw, _ := json.Marshal(badNav)
	files["navigation-declaration.json"] = &fstest.MapFile{Data: badNavRaw}
	if _, err := Load(files, "0.1.0"); err == nil {
		t.Fatal("navigation digest mismatch accepted")
	}
	delete(files, "navigation-declaration.json")
	if _, err := Load(files, "0.1.0"); err == nil {
		t.Fatal("missing navigation declaration accepted")
	}
	files["navigation-declaration.json"] = &fstest.MapFile{Data: rawNav}
	files["index.html"] = &fstest.MapFile{Data: []byte("tampered")}
	if _, err := Load(files, "0.1.0"); err == nil {
		t.Fatal("digest mismatch accepted")
	}
	files["index.html"] = &fstest.MapFile{Data: page}
	if _, err := Load(files, "0.2.0"); err == nil {
		t.Fatal("version mismatch accepted")
	}
}
