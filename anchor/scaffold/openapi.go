package scaffold

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

type openAPIImport struct {
	Title       string
	Version     string
	BaseURL     string
	AllowedHost string
	Tools       []ToolDef
	Contracts   map[string]ToolContract
	Drafts      []SkillDraft
	Warnings    []string
	CredEnv     []string
	Ops         []builtOp
}

type builtOp struct {
	Op       opSpec
	ToolName string
	BaseName string
	Class    opClass
	Schema   map[string]any
}

type opParam struct {
	Name     string
	In       string
	Required bool
	Schema   map[string]any
}

type opSpec struct {
	Method            string
	Path              string
	OperationID       string
	Summary           string
	Description       string
	Params            []opParam
	BodyProps         map[string]map[string]any
	BodyReq           []string
	Security          []any
	HasSecurity       bool
	Tags              []string
	Responses         map[string]any
	ResponseWhitelist bool
	ResponseFields    []string
}

func loadSpecFile(path string) (map[string]any, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if info.Size() > 4<<20 {
		return nil, fmt.Errorf("spec file exceeds 4 MiB")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var doc map[string]any
	if strings.HasSuffix(strings.ToLower(path), ".json") {
		if err := json.Unmarshal(raw, &doc); err != nil {
			return nil, fmt.Errorf("parse JSON spec: %w", err)
		}
		return doc, nil
	}
	if err := json.Unmarshal(raw, &doc); err == nil {
		return doc, nil
	}
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		return nil, fmt.Errorf("parse YAML spec: %w", err)
	}
	return doc, nil
}

func mapString(m map[string]any, key string) string {
	if v, ok := m[key]; ok {
		if s, ok := v.(string); ok {
			return s
		}
	}
	return ""
}

func mapMap(m map[string]any, key string) map[string]any {
	if v, ok := m[key]; ok {
		if out, ok := v.(map[string]any); ok {
			return out
		}
	}
	return nil
}

func mapSlice(m map[string]any, key string) []any {
	if v, ok := m[key]; ok {
		if out, ok := v.([]any); ok {
			return out
		}
	}
	return nil
}

func isIdentRune(r rune) bool {
	return (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '.' || r == '-'
}

func sanitizeName(s string) string {
	var b strings.Builder
	for _, r := range s {
		if isIdentRune(r) {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	out := strings.Trim(b.String(), "_.-")
	if out == "" {
		return "op"
	}
	if !((out[0] >= 'a' && out[0] <= 'z') || (out[0] >= 'A' && out[0] <= 'Z')) {
		out = "p_" + out
	}
	return out
}

func propName(raw string) string {
	out := sanitizeName(strings.ReplaceAll(raw, "-", "_"))
	out = strings.ReplaceAll(out, ".", "_")
	return out
}

func normalizeOpToolName(operationID, method, path string) string {
	base := operationID
	if strings.TrimSpace(base) == "" {
		base = method + "_" + strings.ReplaceAll(strings.Trim(path, "/"), "/", "_")
	}
	base = strings.ToLower(base)
	var b strings.Builder
	prevUnderscore := false
	for _, r := range base {
		ok := (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '_' || r == '-' || r == '.'
		if ok {
			b.WriteRune(r)
			prevUnderscore = r == '_'
			continue
		}
		if !prevUnderscore {
			b.WriteByte('_')
			prevUnderscore = true
		}
	}
	out := strings.Trim(b.String(), "_.-")
	if out == "" {
		out = "root"
	}
	if len(out) > 80 {
		out = out[:80]
	}
	return out
}

func resolverFor(doc map[string]any) func(string) (map[string]any, error) {
	return func(ref string) (map[string]any, error) {
		if !strings.HasPrefix(ref, "#/") {
			return nil, fmt.Errorf("external $ref not allowed: %s", ref)
		}
		parts := strings.Split(strings.TrimPrefix(ref, "#/"), "/")
		var cur any = doc
		for _, part := range parts {
			m, ok := cur.(map[string]any)
			if !ok {
				return nil, fmt.Errorf("unresolved $ref: %s", ref)
			}
			cur, ok = m[part]
			if !ok {
				return nil, fmt.Errorf("unresolved $ref: %s", ref)
			}
		}
		out, ok := cur.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("$ref target is not an object: %s", ref)
		}
		return out, nil
	}
}

func schemaType(src map[string]any) string {
	typ := mapString(src, "type")
	if typ == "" && src["properties"] != nil {
		return "object"
	}
	return typ
}

func applyConstructedType(out map[string]any, src map[string]any, typ string, resolve func(string) (map[string]any, error), depth int) error {
	switch typ {
	case "object":
		out["type"] = "object"
		props, err := convertObjectProps(mapMap(src, "properties"), resolve, depth)
		if err != nil {
			return err
		}
		out["properties"] = props
		out["additionalProperties"] = false
		if req := stringList(mapSlice(src, "required")); len(req) > 0 {
			out["required"] = req
		}
	case "array":
		out["type"] = "array"
		if items, ok := src["items"]; ok {
			conv, err := convertSchema(items, resolve, depth+1)
			if err != nil {
				return err
			}
			out["items"] = conv
		}
	case "string":
		out["type"] = "string"
		out["maxLength"] = 1024
	case "integer", "number", "boolean":
		out["type"] = typ
	default:
		out["type"] = "string"
		out["maxLength"] = 1024
	}
	return nil
}

func applySchemaMeta(out map[string]any, src map[string]any) {
	if desc := mapString(src, "description"); desc != "" {
		if len(desc) > 240 {
			desc = desc[:240]
		}
		out["description"] = desc
	}
	if enum := mapSlice(src, "enum"); len(enum) > 0 && len(enum) <= 64 {
		out["enum"] = enum
	}
	if format := mapString(src, "format"); format == "date-time" || format == "date" || format == "uuid" {
		out["format"] = format
	}
}

func convertSchema(raw any, resolve func(string) (map[string]any, error), depth int) (map[string]any, error) {
	if depth > 8 {
		return map[string]any{"type": "object"}, nil
	}
	src, ok := raw.(map[string]any)
	if !ok || src == nil {
		return map[string]any{"type": "string", "maxLength": 1024}, nil
	}
	if ref := mapString(src, "$ref"); ref != "" {
		target, err := resolve(ref)
		if err != nil {
			return nil, err
		}
		return convertSchema(target, resolve, depth+1)
	}
	typ := schemaType(src)
	out := map[string]any{}
	if err := applyConstructedType(out, src, typ, resolve, depth); err != nil {
		return nil, err
	}
	if typ == "string" {
		if src["maxLength"] != nil {
			out["maxLength"] = src["maxLength"]
		} else {
			out["maxLength"] = 1024
		}
	}
	applySchemaMeta(out, src)
	return out, nil
}

func convertObjectProps(props map[string]any, resolve func(string) (map[string]any, error), depth int) (map[string]any, error) {
	out := map[string]any{}
	keys := make([]string, 0, len(props))
	for k := range props {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		conv, err := convertSchema(props[k], resolve, depth+1)
		if err != nil {
			return nil, err
		}
		out[propName(k)] = conv
	}
	return out, nil
}

func stringList(items []any) []string {
	out := []string{}
	for _, item := range items {
		if s, ok := item.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

func parseOneParam(pm map[string]any, resolve func(string) (map[string]any, error)) (*opParam, error) {
	if ref := mapString(pm, "$ref"); ref != "" {
		target, err := resolve(ref)
		if err != nil {
			return nil, err
		}
		pm = target
	}
	in := mapString(pm, "in")
	if in != "path" && in != "query" && in != "header" {
		return nil, nil
	}
	name := propName(mapString(pm, "name"))
	if name == "" || name == "p_" {
		return nil, nil
	}
	schemaRaw := pm["schema"]
	if schemaRaw == nil && pm["type"] != nil {
		schemaRaw = pm
	}
	conv, err := convertSchema(schemaRaw, resolve, 0)
	if err != nil {
		return nil, err
	}
	required, _ := pm["required"].(bool)
	if in == "path" {
		required = true
	}
	return &opParam{Name: name, In: in, Required: required, Schema: conv}, nil
}

func parseParamList(raw any, resolve func(string) (map[string]any, error)) ([]opParam, error) {
	arr, ok := raw.([]any)
	if !ok {
		return nil, nil
	}
	var out []opParam
	for _, item := range arr {
		pm, ok := item.(map[string]any)
		if !ok {
			continue
		}
		op, err := parseOneParam(pm, resolve)
		if err != nil {
			return nil, err
		}
		if op != nil {
			out = append(out, *op)
		}
	}
	return out, nil
}

func parseRequestBody(raw any, resolve func(string) (map[string]any, error)) (map[string]map[string]any, []string, error) {
	rb, ok := raw.(map[string]any)
	if !ok {
		return nil, nil, nil
	}
	if ref := mapString(rb, "$ref"); ref != "" {
		target, err := resolve(ref)
		if err != nil {
			return nil, nil, err
		}
		rb = target
	}
	content := mapMap(rb, "content")
	var media map[string]any
	if content != nil {
		if m, ok := content["application/json"].(map[string]any); ok {
			media = m
		}
	}
	if media == nil {
		return nil, nil, nil
	}
	conv, err := convertSchema(media["schema"], resolve, 0)
	if err != nil {
		return nil, nil, err
	}
	props, _ := conv["properties"].(map[string]any)
	out := map[string]map[string]any{}
	for k, v := range props {
		if m, ok := v.(map[string]any); ok {
			out[k] = m
		}
	}
	return out, stringList(mapSlice(conv, "required")), nil
}

func parseSwaggerBody(pm map[string]any, resolve func(string) (map[string]any, error)) (map[string]map[string]any, []string, error) {
	if mapString(pm, "in") != "body" {
		return nil, nil, nil
	}
	conv, err := convertSchema(pm["schema"], resolve, 0)
	if err != nil {
		return nil, nil, err
	}
	props, _ := conv["properties"].(map[string]any)
	out := map[string]map[string]any{}
	for k, v := range props {
		if m, ok := v.(map[string]any); ok {
			out[k] = m
		}
	}
	return out, stringList(mapSlice(conv, "required")), nil
}

func swaggerBodyFromParams(raw any, resolve func(string) (map[string]any, error)) (map[string]map[string]any, []string, error) {
	sw, ok := raw.([]any)
	if !ok {
		return nil, nil, nil
	}
	for _, p := range sw {
		pm, ok := p.(map[string]any)
		if !ok {
			continue
		}
		bp, br, err := parseSwaggerBody(pm, resolve)
		if err != nil {
			return nil, nil, err
		}
		if bp != nil {
			return bp, br, nil
		}
	}
	return nil, nil, nil
}

func applySecurity(doc map[string]any, op map[string]any, spec *opSpec) {
	if sec, ok := op["security"].([]any); ok {
		spec.Security = sec
		spec.HasSecurity = len(sec) > 0
		return
	}
	if doc["security"] != nil {
		spec.HasSecurity = true
	}
}

func extractOneOperation(doc map[string]any, pathKey, method string, item, op map[string]any, resolve func(string) (map[string]any, error)) (opSpec, error) {
	params, err := parseParamList(op["parameters"], resolve)
	if err != nil {
		return opSpec{}, err
	}
	itemParams, err := parseParamList(item["parameters"], resolve)
	if err != nil {
		return opSpec{}, err
	}
	params = append(itemParams, params...)
	bodyProps, reqBody, err := parseRequestBody(op["requestBody"], resolve)
	if err != nil {
		return opSpec{}, err
	}
	if bodyProps == nil {
		bodyProps, reqBody, err = swaggerBodyFromParams(op["parameters"], resolve)
		if err != nil {
			return opSpec{}, err
		}
	}
	spec := opSpec{
		Method: strings.ToUpper(method), Path: pathKey,
		OperationID: mapString(op, "operationId"),
		Summary:     mapString(op, "summary"),
		Description: mapString(op, "description"),
		Params:      params, BodyProps: bodyProps, BodyReq: reqBody,
		Tags:      stringList(mapSlice(op, "tags")),
		Responses: mapMap(op, "responses"),
	}
	applySecurity(doc, op, &spec)
	return spec, nil
}

func extractPathOperations(doc map[string]any, pathKey string, item map[string]any, resolve func(string) (map[string]any, error)) ([]opSpec, error) {
	var ops []opSpec
	for _, method := range []string{"get", "post", "put", "patch", "delete", "head", "options"} {
		op, ok := item[method].(map[string]any)
		if !ok {
			continue
		}
		spec, err := extractOneOperation(doc, pathKey, method, item, op, resolve)
		if err != nil {
			return nil, err
		}
		ops = append(ops, spec)
	}
	return ops, nil
}

func extractOperations(doc map[string]any, resolve func(string) (map[string]any, error)) ([]opSpec, error) {
	paths := mapMap(doc, "paths")
	pathKeys := make([]string, 0, len(paths))
	for k := range paths {
		pathKeys = append(pathKeys, k)
	}
	sort.Strings(pathKeys)
	var ops []opSpec
	for _, pathKey := range pathKeys {
		if strings.Contains(pathKey, "..") || !strings.HasPrefix(pathKey, "/") {
			return nil, fmt.Errorf("invalid path template %q", pathKey)
		}
		item, ok := paths[pathKey].(map[string]any)
		if !ok {
			continue
		}
		pathOps, err := extractPathOperations(doc, pathKey, item, resolve)
		if err != nil {
			return nil, err
		}
		ops = append(ops, pathOps...)
	}
	return ops, nil
}

type authScheme struct {
	EnvName string
	Header  string
	Prefix  string
	Exists  bool
}

func detectAuthScheme(doc map[string]any, dept, system string) authScheme {
	defs := mapMap(doc, "securitySchemes")
	if defs == nil {
		defs = mapMap(doc, "securityDefinitions")
	}
	name := "API_TOKEN"
	if len(defs) > 0 {
		keys := make([]string, 0, len(defs))
		for k := range defs {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		name = keys[0]
	}
	env := "AGENTOS_SYS_" + strings.ToUpper(strings.ReplaceAll(dept, "-", "_")) + "__" + strings.ToUpper(strings.ReplaceAll(system, "-", "_")) + "__API_TOKEN"
	scheme := authScheme{EnvName: env, Header: "Authorization", Prefix: "Bearer ", Exists: len(defs) > 0}
	if len(defs) == 0 {
		return scheme
	}
	for _, v := range defs {
		m, ok := v.(map[string]any)
		if !ok {
			continue
		}
		typ := strings.ToLower(mapString(m, "type"))
		if typ == "apikey" {
			scheme.Header = mapString(m, "name")
			if scheme.Header == "" {
				scheme.Header = "X-API-Key"
			}
			scheme.Prefix = ""
			if mapString(m, "in") == "query" {
				scheme.Header = ""
			}
			return scheme
		}
		if typ == "http" && strings.EqualFold(mapString(m, "scheme"), "basic") {
			scheme.Header = "Authorization"
			scheme.Prefix = "Basic "
			return scheme
		}
	}
	_ = name
	return scheme
}

func resolveBaseURL(doc map[string]any, override string) (string, string, error) {
	raw := strings.TrimSpace(override)
	if raw == "" {
		if servers := mapSlice(doc, "servers"); len(servers) > 0 {
			if sm, ok := servers[0].(map[string]any); ok {
				raw = mapString(sm, "url")
			}
		}
	}
	if raw == "" && mapString(doc, "swagger") != "" {
		scheme := "https"
		if schemes := mapSlice(doc, "schemes"); len(schemes) > 0 {
			if s, ok := schemes[0].(string); ok {
				scheme = s
			}
		}
		host := mapString(doc, "host")
		if host != "" {
			raw = scheme + "://" + host + mapString(doc, "basePath")
		}
	}
	raw = strings.TrimRight(strings.TrimSpace(raw), "/")
	if raw == "" {
		return "", "", fmt.Errorf("base URL required: provide --base-url or spec servers[0].url")
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return "", "", fmt.Errorf("invalid base URL %q", raw)
	}
	if u.User != nil {
		return "", "", fmt.Errorf("base URL must not embed credentials")
	}
	return raw, u.Host, nil
}

func buildInputSchema(params []opParam, bodyProps map[string]map[string]any) map[string]any {
	props := map[string]any{}
	required := []string{}
	for _, p := range params {
		props[p.Name] = p.Schema
		if p.Required {
			required = append(required, p.Name)
		}
	}
	for name, schema := range bodyProps {
		props[name] = schema
	}
	schema := map[string]any{"type": "object", "properties": props, "additionalProperties": false}
	if len(required) > 0 {
		schema["required"] = required
	}
	return schema
}

func normalizePathTemplate(rawPath string, params []opParam) string {
	out := rawPath
	for _, p := range params {
		if p.In != "path" {
			continue
		}
		out = strings.ReplaceAll(out, "{"+p.Name+"}", "{"+p.Name+"}")
	}
	return out
}

func rewritePathPlaceholders(rawPath string) string {
	parts := strings.Split(rawPath, "/")
	for i, seg := range parts {
		if strings.HasPrefix(seg, "{") && strings.HasSuffix(seg, "}") {
			name := propName(strings.Trim(seg, "{}"))
			parts[i] = "{" + name + "}"
		}
	}
	return strings.Join(parts, "/")
}

func derefSchema(src map[string]any, resolve func(string) (map[string]any, error)) (map[string]any, error) {
	for depth := 0; depth < 8; depth++ {
		if src == nil {
			return nil, nil
		}
		ref := mapString(src, "$ref")
		if ref == "" {
			return src, nil
		}
		target, err := resolve(ref)
		if err != nil {
			return nil, err
		}
		src = target
	}
	return nil, fmt.Errorf("response schema $ref depth exceeded")
}

func isSuccessStatusCode(code string) bool {
	if len(code) != 3 || code[0] != '2' {
		return false
	}
	return code[1] >= '0' && code[1] <= '9' && code[2] >= '0' && code[2] <= '9'
}

func responseEntrySchema(entry map[string]any, resolve func(string) (map[string]any, error)) (map[string]any, error) {
	if entry == nil {
		return nil, nil
	}
	if ref := mapString(entry, "$ref"); ref != "" {
		target, err := resolve(ref)
		if err != nil {
			return nil, err
		}
		entry = target
	}
	if content := mapMap(entry, "content"); content != nil {
		media, ok := content["application/json"].(map[string]any)
		if !ok {
			return nil, nil
		}
		sch, _ := media["schema"].(map[string]any)
		return sch, nil
	}
	sch, _ := entry["schema"].(map[string]any)
	return sch, nil
}

func responseScalarField(raw any, resolve func(string) (map[string]any, error)) (bool, error) {
	field, ok := raw.(map[string]any)
	if !ok || field == nil {
		return false, nil
	}
	resolved, err := derefSchema(field, resolve)
	if err != nil {
		return false, err
	}
	if resolved == nil || len(mapSlice(resolved, "allOf")) > 0 {
		return false, nil
	}
	switch schemaType(resolved) {
	case "string", "integer", "number", "boolean":
		return true, nil
	default:
		return false, nil
	}
}

func responseFieldSet(schema map[string]any, resolve func(string) (map[string]any, error)) (map[string]bool, bool, error) {
	resolved, err := derefSchema(schema, resolve)
	if err != nil {
		return nil, false, err
	}
	if resolved == nil || len(mapSlice(resolved, "allOf")) > 0 {
		return nil, false, nil
	}
	props := mapMap(resolved, "properties")
	if props == nil {
		if schemaType(resolved) == "object" {
			return map[string]bool{}, true, nil
		}
		return nil, false, nil
	}
	out := map[string]bool{}
	for name, raw := range props {
		if name == "" || len(name) > 64 {
			continue
		}
		ok, ferr := responseScalarField(raw, resolve)
		if ferr != nil {
			return nil, false, ferr
		}
		if ok {
			out[name] = true
		}
	}
	return out, true, nil
}

func successResponseCodes(responses map[string]any) ([]string, bool) {
	if len(responses) == 0 {
		return nil, false
	}
	codes := make([]string, 0, len(responses))
	for code := range responses {
		codes = append(codes, code)
	}
	sort.Strings(codes)
	out := make([]string, 0, len(codes))
	for _, code := range codes {
		if isSuccessStatusCode(code) {
			out = append(out, code)
		}
	}
	return out, len(out) > 0
}

func responseEntryFieldSet(raw any, resolve func(string) (map[string]any, error)) (map[string]bool, bool, error) {
	entry, ok := raw.(map[string]any)
	if !ok {
		return nil, false, nil
	}
	schema, serr := responseEntrySchema(entry, resolve)
	if serr != nil {
		return nil, false, serr
	}
	return responseFieldSet(schema, resolve)
}

func intersectFieldSets(dst, src map[string]bool) {
	for name := range dst {
		if !src[name] {
			delete(dst, name)
		}
	}
}

func sortedFieldSet(set map[string]bool) []string {
	out := make([]string, 0, len(set))
	for name := range set {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

func extractResponseWhitelist(responses map[string]any, resolve func(string) (map[string]any, error)) ([]string, error) {
	codes, ok := successResponseCodes(responses)
	if !ok {
		return nil, nil
	}
	var set map[string]bool
	for _, code := range codes {
		fields, usable, ferr := responseEntryFieldSet(responses[code], resolve)
		if ferr != nil {
			return nil, ferr
		}
		if !usable {
			return nil, nil
		}
		if set == nil {
			set = fields
			continue
		}
		intersectFieldSets(set, fields)
	}
	if set == nil {
		return nil, nil
	}
	out := sortedFieldSet(set)
	if len(out) > 64 {
		return nil, nil
	}
	return out, nil
}

func parseOpenAPI(opts Options, port int) (*openAPIImport, error) {
	doc, err := loadSpecFile(opts.Spec)
	if err != nil {
		return nil, err
	}
	version := mapString(doc, "openapi")
	swagger := mapString(doc, "swagger")
	if version == "" && swagger == "" {
		return nil, fmt.Errorf("spec is neither OpenAPI 3.x nor Swagger 2.0")
	}
	info := mapMap(doc, "info")
	imp := &openAPIImport{
		Title: mapString(info, "title"), Version: mapString(info, "version"),
		Contracts: map[string]ToolContract{},
	}
	baseURL, host, err := resolveBaseURL(doc, opts.BaseURL)
	if err != nil {
		return nil, err
	}
	imp.BaseURL = baseURL
	imp.AllowedHost = host
	opts.BaseURL = baseURL
	resolve := resolverFor(doc)
	ops, err := extractOperations(doc, resolve)
	if err != nil {
		return nil, err
	}
	if len(ops) == 0 {
		return nil, fmt.Errorf("spec contains no operations")
	}
	if len(ops) > 200 {
		return nil, fmt.Errorf("spec contains %d operations, limit is 200", len(ops))
	}
	auth := detectAuthScheme(doc, opts.Dept, opts.System)
	if auth.Exists {
		imp.CredEnv = append(imp.CredEnv, auth.EnvName)
	}
	used := map[string]int{}
	for i := range ops {
		if opts.ResponseWhitelist {
			ops[i].ResponseWhitelist = true
			fields, werr := extractResponseWhitelist(ops[i].Responses, resolve)
			if werr != nil {
				return nil, werr
			}
			ops[i].ResponseFields = fields
		}
		addOperation(imp, opts, ops[i], auth, used)
	}
	if opts.AggregateByTag {
		aggregates, aggWarnings := buildTagAggregateDrafts(opts, imp)
		imp.Drafts = append(imp.Drafts, aggregates...)
		imp.Warnings = append(imp.Warnings, aggWarnings...)
	}
	return imp, nil
}

type opClass struct {
	ReadOnly    bool
	Sensitivity string
	Permission  string
	SideEffect  string
	Rollback    string
	Idempotent  bool
}

func classifyOperation(opts Options, op opSpec) opClass {
	readOnly := op.Method == "GET" || op.Method == "HEAD" || op.Method == "OPTIONS"
	if readOnly {
		return opClass{ReadOnly: true, Sensitivity: "S1", Permission: opts.System + ".read", SideEffect: "read_only", Rollback: "none（只读）", Idempotent: true}
	}
	return opClass{
		ReadOnly: false, Sensitivity: "S2", Permission: opts.System + ".write", SideEffect: "reversible_write",
		Rollback: "none（可逆写：由流程重新操作覆盖；锚不自动回滚）", Idempotent: op.Method == "PUT" || op.Method == "DELETE",
	}
}

func paramDefsFrom(params []opParam) []ParamDef {
	out := make([]ParamDef, 0, len(params))
	for _, p := range params {
		pd := ParamDef{Name: p.Name, In: p.In, Required: p.Required}
		if t, ok := p.Schema["type"].(string); ok {
			pd.Type = t
		}
		if e, ok := p.Schema["enum"].([]any); ok {
			for _, item := range e {
				if s, ok := item.(string); ok {
					pd.Enum = append(pd.Enum, s)
				}
			}
		}
		out = append(out, pd)
	}
	return out
}

func buildHTTPToolDef(opts Options, op opSpec, toolName string, cls opClass, schema map[string]any, auth authScheme) ToolDef {
	desc := op.Summary
	if desc == "" {
		desc = op.Method + " " + op.Path
	}
	if len([]rune(desc)) > 200 {
		desc = truncateRunes(desc, 200)
	}
	bodyNames := make([]string, 0, len(op.BodyProps))
	for k := range op.BodyProps {
		bodyNames = append(bodyNames, k)
	}
	sort.Strings(bodyNames)
	def := ToolDef{
		Name: toolName, Description: desc, InputSchema: schema,
		Annotations: readOnlyAnnotations(cls.ReadOnly), Kind: "http",
		Method: op.Method, Path: rewritePathPlaceholders(op.Path),
		Params: paramDefsFrom(op.Params), BodyFields: bodyNames, RequiredBody: op.BodyReq,
		ReadOnly: cls.ReadOnly,
	}
	if opts.ResponseWhitelist {
		def.ResponseWhitelist = true
		if len(op.ResponseFields) > 0 {
			def.ResponseFields = append([]string(nil), op.ResponseFields...)
		}
	}
	if op.HasSecurity && auth.Exists {
		def.CredentialEnv = auth.EnvName
		def.CredentialHeader = auth.Header
		def.CredentialPrefix = auth.Prefix
	}
	return def
}

func operationToolName(opts Options, op opSpec, used map[string]int, imp *openAPIImport) (string, string) {
	baseName := normalizeOpToolName(op.OperationID, op.Method, op.Path)
	used[baseName]++
	toolSuffix := baseName
	if used[baseName] > 1 {
		toolSuffix = fmt.Sprintf("%s_%d", baseName, used[baseName])
		imp.Warnings = append(imp.Warnings, fmt.Sprintf("duplicate operationId %q renamed to %s", baseName, toolSuffix))
	}
	return opts.System + "." + toolSuffix, baseName
}

func addOperation(imp *openAPIImport, opts Options, op opSpec, auth authScheme, used map[string]int) {
	toolName, baseName := operationToolName(opts, op, used, imp)
	cls := classifyOperation(opts, op)
	schema := buildInputSchema(op.Params, op.BodyProps)
	imp.Ops = append(imp.Ops, builtOp{Op: op, ToolName: toolName, BaseName: baseName, Class: cls, Schema: schema})
	imp.Tools = append(imp.Tools, buildHTTPToolDef(opts, op, toolName, cls, schema, auth))
	tag := "write"
	if cls.ReadOnly {
		tag = "read"
	}
	imp.Contracts[toolName] = ToolContract{
		Permissions: []string{cls.Permission}, Sensitivity: cls.Sensitivity, Rollback: cls.Rollback,
		SideEffect: cls.SideEffect, Idempotent: cls.Idempotent, Tags: []string{"openapi", tag},
	}
	if opts.ResponseWhitelist && len(op.ResponseFields) == 0 {
		imp.Warnings = append(imp.Warnings, fmt.Sprintf("openapi response whitelist: operation %s has no derivable JSON response schema; responses are summary-only (fail-closed)", toolName))
	}
	imp.Drafts = append(imp.Drafts, buildDraftSkill(opts, op, toolName, baseName, cls.ReadOnly, cls.Sensitivity, cls.Permission, cls.SideEffect, false, schema))
}

func readOnlyAnnotations(readOnly bool) map[string]any {
	if readOnly {
		return map[string]any{"readOnlyHint": true, "destructiveHint": false, "idempotentHint": true}
	}
	return map[string]any{"readOnlyHint": false, "destructiveHint": false, "idempotentHint": false}
}

func truncateRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}

func buildDraftSkill(opts Options, op opSpec, toolName, skillID string, readOnly bool, sensitivity, permission, sideEffect string, confirm bool, schema map[string]any) SkillDraft {
	inputs := []string{}
	procParams := map[string]any{}
	for _, p := range op.Params {
		v := "{{event.payload." + p.Name + "}}"
		procParams[p.Name] = v
		inputs = append(inputs, "event.payload."+p.Name)
	}
	bodyProps, _ := schema["properties"].(map[string]any)
	paramSet := map[string]bool{}
	for _, p := range op.Params {
		paramSet[p.Name] = true
	}
	bodyNames := make([]string, 0, len(bodyProps))
	for name := range bodyProps {
		if !paramSet[name] {
			bodyNames = append(bodyNames, name)
		}
	}
	sort.Strings(bodyNames)
	for _, name := range bodyNames {
		procParams[name] = "{{event.payload." + name + "}}"
		inputs = append(inputs, "event.payload."+name)
	}
	inputText := "无"
	if len(inputs) > 0 {
		inputText = strings.Join(inputs, "、")
	}
	sideEffectsText := "只读：" + toolName + "（READ_ONLY，" + sensitivity + "，无审批、无副作用）"
	if !readOnly {
		sideEffectsText = "可逆写：" + toolName + "（REVERSIBLE_WRITE，" + sensitivity + "，需人工审批 + 幂等键）；敏感度与 side_effects 待人工确认"
	}
	summary := op.Summary
	if summary == "" {
		summary = op.Method + " " + op.Path
	}
	category := "openapi-import"
	if len(op.Tags) > 0 {
		category = strings.ToLower(strings.ReplaceAll(op.Tags[0], " ", "-"))
	}
	tag2 := "read"
	if !readOnly {
		tag2 = "write"
	}
	name := op.OperationID
	if name == "" {
		name = toolName
	}
	if len([]rune(name)) > 120 {
		name = truncateRunes(name, 120)
	}
	skillMD := draftSkillMD(opts, toolName, summary, inputText, readOnly, sensitivity, op.ResponseFields)
	outputs := "上游 HTTP 响应摘要（status_code、body_sha256、body_bytes、截断后的 body）与 evidence 字段"
	if opts.ResponseWhitelist {
		fieldsText := "无（仅摘要）"
		if len(op.ResponseFields) > 0 {
			fieldsText = strings.Join(op.ResponseFields, "、")
		}
		outputs = "上游 HTTP 响应白名单字段（" + fieldsText + "；仅取响应 schema 顶层标量字段，原始响应体不回传、不入回执与审计）与 status_code、body_sha256、body_bytes、evidence 摘要"
	}
	return SkillDraft{
		SkillID: skillID, Version: "1.0.0", Name: name,
		Purpose:     truncateRunes(summary, 300),
		Summary:     truncateRunes("OpenAPI 导入草稿："+summary+"；敏感度与权限需人工确认后方可发布（sensitivity_confirmed=false）。", 3500),
		Inputs:      inputText,
		Outputs:     outputs,
		SideEffects: sideEffectsText, Permissions: []string{permission},
		Sensitivity: sensitivity, BoundTools: []string{toolName},
		Category: category, Tags: []string{"openapi", "draft", tag2},
		ProcedureParams: procParams, SkillMD: skillMD, Confirmed: confirm, Draft: true,
	}
}

func draftSkillMD(opts Options, toolName, summary, inputText string, readOnly bool, sensitivity string, responseFields []string) string {
	var b strings.Builder
	b.WriteString("# OpenAPI 导入草稿：" + toolName + "\n\n")
	b.WriteString("## 何时使用\n\n" + summary + "。本技能为 OpenAPI 导入自动生成的草稿，人工确认前不得发布。\n\n")
	b.WriteString("## 输入\n\n" + inputText + "\n\n")
	b.WriteString("## 流程\n\n1. 调用 `" + toolName + "`，参数来自事件上下文。\n2. 读取响应摘要与证据字段。\n\n")
	b.WriteString("## 边界\n\n- 仅访问已登记主机白名单 `" + opts.BaseURL + "` 下的路径，不代理任意 URL。\n- 请求超时、响应体上限与重定向禁止跨主机。\n- 敏感度候选为 " + sensitivity + "；请按业务后果调整并设置 `sensitivity_confirmed: true`。\n- 写操作必须经过审批与幂等键；无自由命令/脚本。\n")
	if opts.ResponseWhitelist {
		fieldsText := "无（仅摘要，fail-closed）"
		if len(responseFields) > 0 {
			fieldsText = strings.Join(responseFields, "、")
		}
		b.WriteString("- 响应只取白名单字段（" + fieldsText + "）与摘要；原始响应体不整包入回执与审计。\n")
	}
	b.WriteString("\n")
	if readOnly {
		b.WriteString("## 只读说明\n\n- 只读操作：无审批、无副作用。\n")
	} else {
		b.WriteString("## 只读说明\n\n- 本技能为写操作草稿：需人工确认敏感度、回滚语义与审批要求。\n")
	}
	return b.String()
}

func specBaseURL(opts Options) (string, string) {
	imp, err := parseOpenAPI(opts, 0)
	if err != nil {
		return "", ""
	}
	return imp.BaseURL, imp.AllowedHost
}

func specPathFor(opts Options) string {
	abs, _ := filepath.Abs(opts.Spec)
	return abs
}
