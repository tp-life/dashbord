package devtools

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	yaml "go.yaml.in/yaml/v3"

	"dashbord/internal/store"
)

const maxImportBytes = 10 << 20

// importPlan is a parsed Postman collection or OpenAPI document, ready to be previewed or saved.
type importPlan struct {
	Format   string // Postman v2.1 | OpenAPI 3.x
	Name     string
	Headers  []store.DevtoolsKV
	Auth     store.DevtoolsAuth
	Vars     []store.DevtoolsVar
	Folders  []string
	Requests []importRequest
	Warnings []string

	seenWarn map[string]bool
}

type importRequest struct {
	Folder string // "" = collection root
	Req    store.DevtoolsRequest
}

func (p *importPlan) warn(format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	if p.seenWarn == nil {
		p.seenWarn = map[string]bool{}
	}
	if !p.seenWarn[msg] {
		p.seenWarn[msg] = true
		p.Warnings = append(p.Warnings, msg)
	}
}

func (p *importPlan) folder(name string) {
	for _, f := range p.Folders {
		if f == name {
			return
		}
	}
	p.Folders = append(p.Folders, name)
}

type obj = map[string]any

func asObj(v any) obj { o, _ := v.(obj); return o }
func asList(v any) []any {
	l, _ := v.([]any)
	return l
}
func asStr(v any) string {
	switch t := v.(type) {
	case nil:
		return ""
	case string:
		return t
	case time.Time:
		return t.Format(time.RFC3339)
	case obj, []any:
		raw, _ := json.Marshal(t)
		return string(raw)
	}
	return fmt.Sprint(v)
}
func asBool(v any) bool { b, _ := v.(bool); return b }

// plainMaps turns the map[any]any values YAML produces for non-string keys (status codes) into
// string-keyed maps.
func plainMaps(v any) any {
	switch t := v.(type) {
	case map[any]any:
		out := obj{}
		for k, x := range t {
			out[fmt.Sprint(k)] = plainMaps(x)
		}
		return out
	case obj:
		for k, x := range t {
			t[k] = plainMaps(x)
		}
	case []any:
		for i, x := range t {
			t[i] = plainMaps(x)
		}
	}
	return v
}

func parseImport(content string) (*importPlan, error) {
	if len(content) > maxImportBytes {
		return nil, errors.New("文件不能超过 10 MB")
	}
	content = strings.TrimPrefix(strings.TrimSpace(content), "\ufeff")
	var doc any
	if strings.HasPrefix(content, "{") {
		dec := json.NewDecoder(strings.NewReader(content))
		dec.UseNumber() // keeps large IDs in examples intact
		if err := dec.Decode(&doc); err != nil {
			return nil, fmt.Errorf("JSON 解析失败：%w", err)
		}
	} else if err := yaml.Unmarshal([]byte(content), &doc); err != nil {
		return nil, fmt.Errorf("YAML 解析失败：%w", err)
	}
	root := asObj(plainMaps(doc))
	// Postman's API and some exports wrap the collection.
	if c := asObj(root["collection"]); c != nil && root["info"] == nil {
		root = c
	}
	var p *importPlan
	switch {
	case strings.HasPrefix(asStr(root["openapi"]), "3."):
		p = parseOpenAPI(root)
	case root["swagger"] != nil:
		return nil, errors.New("不支持 Swagger 2.0，请先转换为 OpenAPI 3（例如用 Swagger Editor）")
	case strings.Contains(asStr(asObj(root["info"])["schema"]), "/collection/v2."):
		p = parsePostman(root)
	default:
		return nil, errors.New("无法识别的文件：支持 Postman Collection v2.x 与 OpenAPI 3.x")
	}
	if len(p.Requests) == 0 {
		return nil, errors.New("文件中没有可导入的请求")
	}
	if strings.TrimSpace(p.Name) == "" {
		p.Name = "导入的集合"
	}
	return p, nil
}

func newImportRequest(name, method string) store.DevtoolsRequest {
	return store.DevtoolsRequest{
		Name: name, Method: strings.ToUpper(method), Params: []store.DevtoolsKV{}, Headers: []store.DevtoolsKV{},
		Body: store.DevtoolsRequestBody{Mode: "none"}, Auth: store.DevtoolsAuth{Type: "inherit"},
		Options: store.DevtoolsRequestOptions{TimeoutSec: 30, FollowRedirects: true},
	}
}

// ---------------------------------------------------------------- Postman v2.x

func parsePostman(root obj) *importPlan {
	p := &importPlan{Format: "Postman", Name: asStr(asObj(root["info"])["name"]), Auth: store.DevtoolsAuth{Type: "none"}}
	if a := p.postmanAuth(root["auth"]); a != nil {
		p.Auth = *a
	}
	scripts := len(asList(root["event"]))
	for _, v := range asList(root["variable"]) {
		o := asObj(v)
		key := asStr(o["key"])
		if key == "" {
			key = asStr(o["id"])
		}
		if key != "" {
			p.Vars = append(p.Vars, store.DevtoolsVar{Key: key, Value: asStr(o["value"]), Secret: asStr(o["type"]) == "secret", Enabled: !asBool(o["disabled"])})
		}
	}
	var walk func(items []any, folder string, auth *store.DevtoolsAuth)
	walk = func(items []any, folder string, auth *store.DevtoolsAuth) {
		for _, v := range items {
			it := asObj(v)
			name := asStr(it["name"])
			scripts += len(asList(it["event"]))
			if sub, isFolder := it["item"]; isFolder {
				path := name
				if folder != "" {
					path = folder + " / " + name
				}
				next := auth
				if a := p.postmanAuth(it["auth"]); a != nil {
					next = a
				}
				p.folder(path)
				walk(asList(sub), path, next)
				continue
			}
			if r, ok := p.postmanRequest(name, it["request"]); ok {
				if r.Auth.Type == "inherit" && auth != nil {
					r.Auth = *auth
				}
				p.Requests = append(p.Requests, importRequest{folder, r})
			}
		}
	}
	walk(asList(root["item"]), "", nil)
	if scripts > 0 {
		p.warn("忽略了 %d 个前置 / 测试脚本", scripts)
	}
	return p
}

func postmanKVs(v any) []store.DevtoolsKV {
	out := []store.DevtoolsKV{}
	for _, x := range asList(v) {
		o := asObj(x)
		if k := asStr(o["key"]); k != "" {
			out = append(out, store.DevtoolsKV{Key: k, Value: asStr(o["value"]), Enabled: !asBool(o["disabled"])})
		}
	}
	return out
}

func (p *importPlan) postmanRequest(name string, v any) (store.DevtoolsRequest, bool) {
	if s, ok := v.(string); ok { // shorthand: just the URL
		r := newImportRequest(name, "GET")
		r.URL = s
		return r, s != ""
	}
	o := asObj(v)
	if o == nil {
		return store.DevtoolsRequest{}, false
	}
	method := asStr(o["method"])
	if method == "" {
		method = "GET"
	}
	r := newImportRequest(name, method)
	if u := asObj(o["url"]); u != nil {
		r.URL = asStr(u["raw"])
		if _, ok := u["query"]; ok {
			r.Params = postmanKVs(u["query"])
			r.URL, _, _ = strings.Cut(r.URL, "?")
		}
		for _, x := range asList(u["variable"]) {
			pv := asObj(x)
			key, val := asStr(pv["key"]), asStr(pv["value"])
			if key == "" {
				continue
			}
			if val == "" {
				val = "{{" + key + "}}"
			}
			parts := strings.Split(r.URL, "/")
			for i := range parts {
				if parts[i] == ":"+key {
					parts[i] = val
				}
			}
			r.URL = strings.Join(parts, "/")
		}
	} else {
		r.URL = asStr(o["url"])
	}
	r.Headers = postmanKVs(o["header"])
	if a := p.postmanAuth(o["auth"]); a != nil {
		r.Auth = *a
	}
	if b := asObj(o["body"]); b != nil && !asBool(b["disabled"]) {
		switch mode := asStr(b["mode"]); mode {
		case "raw":
			r.Body = store.DevtoolsRequestBody{Mode: "raw", Raw: asStr(b["raw"])}
			if asStr(asObj(asObj(b["options"])["raw"])["language"]) == "json" || json.Valid([]byte(r.Body.Raw)) && r.Body.Raw != "" {
				r.Body.Mode = "json"
			}
		case "urlencoded":
			r.Body = store.DevtoolsRequestBody{Mode: "urlencoded", Form: postmanKVs(b["urlencoded"])}
		case "formdata":
			var fields []any
			for _, f := range asList(b["formdata"]) {
				if asStr(asObj(f)["type"]) == "file" {
					p.warn("忽略了表单中的文件字段（暂不支持上传文件）")
					continue
				}
				fields = append(fields, f)
			}
			r.Body = store.DevtoolsRequestBody{Mode: "multipart", Form: postmanKVs(fields)}
		case "graphql":
			g := asObj(b["graphql"])
			body := obj{"query": asStr(g["query"])}
			var vars any
			if json.Unmarshal([]byte(asStr(g["variables"])), &vars) == nil && vars != nil {
				body["variables"] = vars
			}
			raw, _ := json.MarshalIndent(body, "", "  ")
			r.Body = store.DevtoolsRequestBody{Mode: "json", Raw: string(raw)}
		case "file":
			p.warn("忽略了以文件作为请求体的内容")
		}
	}
	if raw, _ := json.Marshal(r); strings.Contains(string(raw), "{{$") {
		p.warn("包含 Postman 动态变量（如 {{$guid}}），需要手动替换")
	}
	return r, true
}

// postmanAuth returns nil when the element defines no auth (it inherits).
func (p *importPlan) postmanAuth(v any) *store.DevtoolsAuth {
	o := asObj(v)
	if o == nil {
		return nil
	}
	kind := asStr(o["type"])
	get := func(key string) string { // v2.1 lists attributes, v2.0 has an object
		if m := asObj(o[kind]); m != nil {
			return asStr(m[key])
		}
		for _, x := range asList(o[kind]) {
			if a := asObj(x); asStr(a["key"]) == key {
				return asStr(a["value"])
			}
		}
		return ""
	}
	switch kind {
	case "noauth":
		return &store.DevtoolsAuth{Type: "none"}
	case "bearer":
		return &store.DevtoolsAuth{Type: "bearer", Secret: get("token")}
	case "basic":
		return &store.DevtoolsAuth{Type: "basic", Username: get("username"), Secret: get("password")}
	case "apikey":
		in := "header"
		if get("in") == "query" {
			in = "query"
		}
		return &store.DevtoolsAuth{Type: "apikey", KeyName: get("key"), KeyIn: in, Secret: get("value")}
	}
	p.warn("不支持的认证方式「%s」，已设为无认证", kind)
	return &store.DevtoolsAuth{Type: "none"}
}

// ---------------------------------------------------------------- OpenAPI 3.x

type openAPI struct {
	root obj
	plan *importPlan
}

var openAPIMethods = []string{"get", "post", "put", "patch", "delete", "head", "options"}

func parseOpenAPI(root obj) *importPlan {
	p := &importPlan{Format: "OpenAPI " + asStr(root["openapi"]), Name: asStr(asObj(root["info"])["title"]), Auth: store.DevtoolsAuth{Type: "none"}}
	d := &openAPI{root, p}

	base := ""
	if servers := asList(root["servers"]); len(servers) > 0 {
		s := asObj(servers[0])
		base = strings.TrimRight(asStr(s["url"]), "/")
		for name, v := range asObj(s["variables"]) {
			base = strings.ReplaceAll(base, "{"+name+"}", asStr(asObj(v)["default"]))
		}
		if len(servers) > 1 {
			p.warn("文件定义了 %d 个服务器地址，只使用第一个", len(servers))
		}
	}
	if !strings.Contains(base, "://") {
		p.warn("文件没有完整的服务器地址，请在集合变量 base_url 中填写")
	}
	p.Vars = append(p.Vars, store.DevtoolsVar{Key: "base_url", Value: base, Enabled: true})
	if a := d.security(root["security"]); a != nil {
		p.Auth = *a
	}

	paths := asObj(root["paths"])
	keys := make([]string, 0, len(paths))
	for k := range paths {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	pathVars := map[string]bool{}
	for _, path := range keys {
		item := d.deref(paths[path])
		for _, method := range openAPIMethods {
			op := asObj(item[method])
			if op == nil {
				continue
			}
			name := asStr(op["summary"])
			if name == "" {
				name = asStr(op["operationId"])
			}
			if name == "" {
				name = strings.ToUpper(method) + " " + path
			}
			r := newImportRequest(name, method)
			r.URL = "{{base_url}}" + path
			d.params(&r, append(append([]any{}, asList(item["parameters"])...), asList(op["parameters"])...), pathVars)
			d.body(&r, op["requestBody"])
			if sec, ok := op["security"]; ok {
				if a := d.security(sec); a != nil && *a != p.Auth {
					r.Auth = *a
				}
			}
			folder := ""
			if tags := asList(op["tags"]); len(tags) > 0 {
				folder = asStr(tags[0])
				p.folder(folder)
			}
			p.Requests = append(p.Requests, importRequest{folder, r})
		}
	}
	return p
}

// deref follows local references ("#/components/…"); anything else is never fetched.
func (d *openAPI) deref(v any) obj {
	for range 10 {
		o := asObj(v)
		ref, ok := o["$ref"].(string)
		if !ok {
			return o
		}
		path, local := strings.CutPrefix(ref, "#/")
		if !local {
			d.plan.warn("忽略了外部引用 %s", ref)
			return nil
		}
		var cur any = d.root
		for _, seg := range strings.Split(path, "/") {
			seg, _ = url.PathUnescape(seg)
			cur = asObj(cur)[strings.ReplaceAll(strings.ReplaceAll(seg, "~1", "/"), "~0", "~")]
		}
		v = cur
	}
	return nil
}

func (d *openAPI) params(r *store.DevtoolsRequest, list []any, pathVars map[string]bool) {
	// An operation's parameter replaces the path's one with the same name and location.
	last := map[string]int{}
	ps := make([]obj, len(list))
	for i, v := range list {
		ps[i] = d.deref(v)
		last[asStr(ps[i]["in"])+":"+asStr(ps[i]["name"])] = i
	}
	for i, o := range ps {
		name, in := asStr(o["name"]), asStr(o["in"])
		if name == "" || last[in+":"+name] != i {
			continue
		}
		val := ""
		if s := d.paramSample(o); s != nil {
			val = asStr(s)
		}
		kv := store.DevtoolsKV{Key: name, Value: val, Enabled: asBool(o["required"])}
		switch in {
		case "path":
			key := varName(name)
			r.URL = strings.ReplaceAll(r.URL, "{"+name+"}", "{{"+key+"}}")
			if !pathVars[key] {
				pathVars[key] = true
				d.plan.Vars = append(d.plan.Vars, store.DevtoolsVar{Key: key, Value: val, Enabled: true})
			}
		case "query":
			r.Params = append(r.Params, kv)
		case "header":
			r.Headers = append(r.Headers, kv)
		case "cookie":
			d.plan.warn("忽略了 Cookie 参数")
		}
	}
}

// varName makes a parameter name usable inside {{…}}.
func varName(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '.' || r == '-' {
			return r
		}
		return '_'
	}, s)
}

func (d *openAPI) example(o obj) (any, bool) {
	if v, ok := o["example"]; ok {
		return v, true
	}
	exs := asObj(o["examples"])
	names := make([]string, 0, len(exs))
	for k := range exs {
		names = append(names, k)
	}
	sort.Strings(names)
	for _, k := range names {
		if v, ok := d.deref(exs[k])["value"]; ok {
			return v, true
		}
	}
	return nil, false
}

func (d *openAPI) paramSample(o obj) any {
	if v, ok := d.example(o); ok {
		return v
	}
	s := d.deref(o["schema"])
	for _, k := range []string{"example", "default"} {
		if v, ok := s[k]; ok {
			return v
		}
	}
	if e := asList(s["enum"]); len(e) > 0 {
		return e[0]
	}
	return nil
}

func (d *openAPI) body(r *store.DevtoolsRequest, v any) {
	content := asObj(d.deref(v)["content"])
	if len(content) == 0 {
		return
	}
	types := make([]string, 0, len(content))
	for k := range content {
		types = append(types, k)
	}
	sort.Strings(types)
	pick := func(match func(string) bool) (string, obj) {
		for _, t := range types {
			if match(strings.ToLower(t)) {
				return t, asObj(content[t])
			}
		}
		return "", nil
	}
	sample := func(media obj) any {
		if v, ok := d.example(media); ok {
			return v
		}
		return d.sample(media["schema"], 0)
	}
	if t, media := pick(func(t string) bool { return strings.Contains(t, "json") }); media != nil {
		raw, _ := json.MarshalIndent(sample(media), "", "  ")
		r.Body = store.DevtoolsRequestBody{Mode: "json", Raw: string(raw)}
		if t != "application/json" && !strings.Contains(t, "*") {
			r.Headers = append(r.Headers, store.DevtoolsKV{Key: "Content-Type", Value: t, Enabled: true})
		}
		return
	}
	for _, f := range [][2]string{{"application/x-www-form-urlencoded", "urlencoded"}, {"multipart/form-data", "multipart"}} {
		if _, media := pick(func(t string) bool { return strings.HasPrefix(t, f[0]) }); media != nil {
			fields := asObj(sample(media))
			names := make([]string, 0, len(fields))
			for k := range fields {
				names = append(names, k)
			}
			sort.Strings(names)
			form := []store.DevtoolsKV{}
			for _, k := range names {
				form = append(form, store.DevtoolsKV{Key: k, Value: asStr(fields[k]), Enabled: true})
			}
			r.Body = store.DevtoolsRequestBody{Mode: f[1], Form: form}
			return
		}
	}
	raw := ""
	if v, ok := d.example(asObj(content[types[0]])); ok {
		raw = asStr(v)
	}
	r.Body = store.DevtoolsRequestBody{Mode: "raw", Raw: raw}
	r.Headers = append(r.Headers, store.DevtoolsKV{Key: "Content-Type", Value: types[0], Enabled: true})
}

// sample builds an example value from a schema; depth bounds recursive schemas.
func (d *openAPI) sample(v any, depth int) any {
	s := d.deref(v)
	if s == nil || depth > 6 {
		return nil
	}
	for _, k := range []string{"example", "default", "const"} {
		if x, ok := s[k]; ok {
			return x
		}
	}
	for _, k := range []string{"examples", "enum"} {
		if l := asList(s[k]); len(l) > 0 {
			return l[0]
		}
	}
	if all := asList(s["allOf"]); len(all) > 0 {
		out := obj{}
		for _, x := range append(all, obj{"properties": s["properties"]}) {
			for k, val := range asObj(d.sample(x, depth+1)) {
				out[k] = val
			}
		}
		return out
	}
	for _, k := range []string{"oneOf", "anyOf"} {
		if l := asList(s[k]); len(l) > 0 {
			return d.sample(l[0], depth+1)
		}
	}
	typ := asStr(s["type"])
	for _, t := range asList(s["type"]) { // 3.1: ["string", "null"]
		if typ = asStr(t); typ != "null" {
			break
		}
	}
	switch {
	case typ == "object" || s["properties"] != nil:
		out := obj{}
		for k, x := range asObj(s["properties"]) {
			if ps := d.deref(x); !asBool(ps["readOnly"]) {
				out[k] = d.sample(x, depth+1)
			}
		}
		return out
	case typ == "array":
		if x := d.sample(s["items"], depth+1); x != nil {
			return []any{x}
		}
		return []any{}
	case typ == "integer" || typ == "number":
		if m, ok := s["minimum"]; ok {
			return m
		}
		return 0
	case typ == "boolean":
		return false
	case typ == "string":
		switch asStr(s["format"]) {
		case "date-time":
			return "2026-01-01T00:00:00Z"
		case "date":
			return "2026-01-01"
		case "uuid":
			return "00000000-0000-0000-0000-000000000000"
		case "email":
			return "user@example.com"
		}
		return ""
	}
	return nil
}

// security maps the first usable requirement to an auth setting; nil = nothing declared.
func (d *openAPI) security(v any) *store.DevtoolsAuth {
	if v == nil {
		return nil
	}
	schemes := asObj(asObj(d.root["components"])["securitySchemes"])
	for _, req := range asList(v) {
		names := make([]string, 0, 1)
		for n := range asObj(req) {
			names = append(names, n)
		}
		sort.Strings(names)
		for _, n := range names {
			s := d.deref(schemes[n])
			switch typ := asStr(s["type"]); {
			case typ == "http" && strings.EqualFold(asStr(s["scheme"]), "basic"):
				return &store.DevtoolsAuth{Type: "basic"}
			case typ == "http", typ == "oauth2", typ == "openIdConnect":
				return &store.DevtoolsAuth{Type: "bearer"}
			case typ == "apiKey" && asStr(s["in"]) != "cookie":
				return &store.DevtoolsAuth{Type: "apikey", KeyName: asStr(s["name"]), KeyIn: asStr(s["in"])}
			default:
				d.plan.warn("不支持的认证方式「%s」", n)
			}
		}
	}
	return &store.DevtoolsAuth{Type: "none"}
}

// ---------------------------------------------------------------- HTTP

type importSummary struct {
	Format       string   `json:"format"`
	Name         string   `json:"name"`
	Folders      int      `json:"folders"`
	Requests     int      `json:"requests"`
	Vars         int      `json:"vars"`
	Sample       []string `json:"sample"`
	Warnings     []string `json:"warnings"`
	CollectionID string   `json:"collection_id,omitempty"`
}

// handleImport previews a document, or with "save" creates a new collection from it.
func (m *Module) handleImport(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Content string `json:"content"`
		Save    bool   `json:"save"`
	}
	// Escaping can double the size of the JSON-encoded file.
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2*maxImportBytes+1024)).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "文件无法读取或超过 10 MB"})
		return
	}
	p, err := parseImport(body.Content)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	sum := importSummary{Format: p.Format, Name: p.Name, Folders: len(p.Folders), Requests: len(p.Requests), Vars: len(p.Vars), Sample: []string{}, Warnings: p.Warnings}
	for _, q := range p.Requests {
		if len(sum.Sample) == 8 {
			break
		}
		sum.Sample = append(sum.Sample, q.Req.Method+" "+q.Req.Name)
	}
	if body.Save {
		if sum.CollectionID, err = m.saveImport(p); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		m.emitChanged()
	}
	writeJSON(w, http.StatusOK, sum)
}

// saveImport writes the plan as a new collection; on failure nothing of it is left behind.
func (m *Module) saveImport(p *importPlan) (id string, err error) {
	col, err := m.Store.SaveDevtoolsCollection(store.DevtoolsCollection{Name: p.Name, DefaultHeaders: p.Headers, Auth: p.Auth})
	if err != nil {
		return "", err
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, m.Store.DeleteDevtoolsCollection(col.ID))
		}
	}()
	folders := map[string]string{}
	for i, name := range p.Folders {
		f, err := m.Store.SaveDevtoolsFolder(store.DevtoolsFolder{CollectionID: col.ID, Name: name, Sort: i})
		if err != nil {
			return "", err
		}
		folders[name] = f.ID
	}
	for _, v := range p.Vars {
		v.Scope, v.ScopeID = "collection", col.ID
		if _, err := m.Store.SaveDevtoolsVar(v); err != nil {
			return "", err
		}
	}
	for i, q := range p.Requests {
		q.Req.CollectionID, q.Req.FolderID, q.Req.Sort = col.ID, folders[q.Folder], i
		if _, err := m.Store.SaveDevtoolsRequest(q.Req); err != nil {
			return "", err
		}
	}
	return col.ID, nil
}
