package dashboard

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"path"
	"regexp"
	"strings"

	"github.com/verdantflarehub/verdantflare-app-resources/internal/strictjson"
)

type Assets struct {
	declaration, index, navigation []byte
	files                          map[string][]byte
}
type declaration struct {
	SchemaVersion int    `json:"schemaVersion"`
	AppID         string `json:"appId"`
	AppVersion    string `json:"appVersion"`
	Dashboard     struct {
		EntryRef             string   `json:"entryRef"`
		ArtifactDigest       string   `json:"artifactDigest"`
		Adapter              string   `json:"adapter"`
		SDKMajor             int      `json:"sdkMajor"`
		MinimumSDKVersion    string   `json:"minimumSdkVersion"`
		RequiredCapabilities []string `json:"requiredCapabilities"`
		OptionalCapabilities []string `json:"optionalCapabilities"`
		AppAPIPolicyRef      string   `json:"appApiPolicyRef"`
		KeepAlive            bool     `json:"keepAlive"`
	} `json:"dashboard"`
}

var safeName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._/-]{0,255}$`)

func validName(name string) bool {
	return safeName.MatchString(name) && path.Clean(name) == name && !strings.Contains(name, "//") && !strings.Contains(name, "/.")
}
func hash(data []byte) string { h := sha256.Sum256(data); return hex.EncodeToString(h[:]) }

func Load(root fs.FS, version string) (*Assets, error) {
	read := func(name string, max int64) ([]byte, error) {
		f, err := root.Open(name)
		if err != nil {
			return nil, err
		}
		defer f.Close()
		b, err := io.ReadAll(io.LimitReader(f, max+1))
		if err != nil || int64(len(b)) > max {
			return nil, errors.New("invalid dashboard asset size")
		}
		return b, nil
	}
	d, err := read("dashboard-declaration.json", 64<<10)
	if err != nil {
		return nil, err
	}
	index, err := read("asset-index.json", 64<<10)
	if err != nil {
		return nil, err
	}
	var metadata declaration
	if strictjson.Decode(bytes.NewReader(d), 64<<10, &metadata) != nil || metadata.SchemaVersion != 1 || metadata.AppID != "resources" || metadata.AppVersion != version ||
		metadata.Dashboard.EntryRef != "dashboard/index.html" || metadata.Dashboard.Adapter != "wujie" || metadata.Dashboard.SDKMajor != 1 ||
		metadata.Dashboard.MinimumSDKVersion != "1.1.0" ||
		metadata.Dashboard.AppAPIPolicyRef != "resources-dashboard-v1" || metadata.Dashboard.ArtifactDigest != "sha256:"+hash(index) {
		return nil, errors.New("invalid dashboard declaration")
	}
	var entries struct {
		SchemaVersion int               `json:"schemaVersion"`
		Files         map[string]string `json:"files"`
	}
	if strictjson.Decode(bytes.NewReader(index), 64<<10, &entries) != nil || entries.SchemaVersion != 1 || len(entries.Files) < 1 || len(entries.Files) > 256 || entries.Files["index.html"] == "" {
		return nil, errors.New("invalid dashboard index")
	}
	navigation, err := read("navigation-declaration.json", 64<<10)
	if err != nil {
		return nil, err
	}
	var nav navigationDeclaration
	if strictjson.Decode(bytes.NewReader(navigation), 64<<10, &nav) != nil || !validResourcesNavigation(nav, metadata.AppID, version, metadata.Dashboard.ArtifactDigest) {
		return nil, errors.New("invalid navigation declaration")
	}
	a := &Assets{d, index, navigation, map[string][]byte{}}
	for name, digest := range entries.Files {
		if !validName(name) || MIME(name) == "" {
			return nil, errors.New("invalid dashboard path")
		}
		b, err := read(name, 4<<20)
		if err != nil || hash(b) != digest {
			return nil, errors.New("dashboard integrity check failed")
		}
		a.files[name] = b
	}
	return a, nil
}
func MIME(name string) string {
	switch path.Ext(name) {
	case ".html":
		return "text/html; charset=utf-8"
	case ".js", ".mjs":
		return "text/javascript; charset=utf-8"
	case ".css":
		return "text/css; charset=utf-8"
	}
	return ""
}
func (a *Assets) Declaration() []byte { return a.declaration }
func (a *Assets) Index() []byte       { return a.index }
func (a *Assets) Navigation() []byte  { return a.navigation }

type navigationChild struct {
	EntryID       string `json:"entryId"`
	Title         string `json:"title"`
	Route         string `json:"route"`
	AccessRuleRef string `json:"accessRuleRef"`
	Order         int    `json:"order"`
}

type navigationDeclaration struct {
	SchemaVersion  int    `json:"schemaVersion"`
	AppID          string `json:"appId"`
	AppVersion     string `json:"appVersion"`
	ArtifactDigest string `json:"artifactDigest"`
	Entry          struct {
		EntryID       string            `json:"entryId"`
		Title         string            `json:"title"`
		IconRef       string            `json:"iconRef"`
		Route         string            `json:"route"`
		AccessRuleRef string            `json:"accessRuleRef"`
		Children      []navigationChild `json:"children"`
	} `json:"entry"`
}

func validResourcesNavigation(nav navigationDeclaration, appID, version, artifactDigest string) bool {
	if nav.SchemaVersion != 2 || nav.AppID != appID || nav.AppVersion != version || nav.ArtifactDigest != artifactDigest {
		return false
	}
	if nav.Entry.EntryID != "main" || nav.Entry.Title != "资源管理" || nav.Entry.IconRef != "server" || nav.Entry.Route != "/" || nav.Entry.AccessRuleRef != "resources-read" {
		return false
	}
	expected := []navigationChild{
		{EntryID: "monitor", Title: "资源监控", Route: "/", AccessRuleRef: "resources-read", Order: 10},
		{EntryID: "storage", Title: "存储管理", Route: "/storage", AccessRuleRef: "resources-read", Order: 20},
		{EntryID: "tasks", Title: "任务监控", Route: "/tasks", AccessRuleRef: "resources-read", Order: 30},
		{EntryID: "leases", Title: "租约管理", Route: "/leases", AccessRuleRef: "resources-read", Order: 40},
	}
	if len(nav.Entry.Children) != len(expected) {
		return false
	}
	for i := range expected {
		if nav.Entry.Children[i] != expected[i] {
			return false
		}
	}
	return true
}
func (a *Assets) File(name string) ([]byte, string, bool) {
	if !validName(name) {
		return nil, "", false
	}
	data, ok := a.files[name]
	return data, MIME(name), ok
}
