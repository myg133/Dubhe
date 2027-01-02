package ir

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

var (
	endpointIDPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,127}$`)
	placeholderRegex  = regexp.MustCompile(`\{([^{}]+)\}`)
	argNamePattern    = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.-]{0,63}$`)
	flagPattern       = regexp.MustCompile(`^--?[A-Za-z0-9][A-Za-z0-9-]{0,63}$`)
	shorthandPattern  = regexp.MustCompile(`^-[A-Za-z0-9]$`)
)

var allowedSchemaKeywords = map[string]bool{
	"$ref": true, "type": true, "format": true, "title": true, "description": true,
	"default": true, "enum": true, "const": true, "nullable": true, "properties": true,
	"required": true, "additionalProperties": true, "items": true, "minItems": true,
	"maxItems": true, "uniqueItems": true, "minimum": true, "maximum": true,
	"exclusiveMinimum": true, "exclusiveMaximum": true, "multipleOf": true,
	"minLength": true, "maxLength": true, "pattern": true, "oneOf": true, "anyOf": true,
	"allOf": true, "not": true, "readOnly": true, "writeOnly": true, "deprecated": true,
	"example": true, "examples": true, "propertyNames": true, "minProperties": true,
	"maxProperties": true,
}

func decodeStrictJSON(data []byte, out any, category, label string) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(out); err != nil {
		return newError(category, "%s: %v", label, err)
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return newError(category, "%s: trailing data", label)
	}
	return nil
}

func validateAbsPath(p string) error {
	if p == "" || strings.TrimSpace(p) != p {
		return fmt.Errorf("empty or padded path")
	}
	if strings.ContainsAny(p, "*?\"'<>|\x00") {
		return fmt.Errorf("path contains forbidden characters")
	}
	for _, r := range p {
		if r < 0x20 || r == 0x7f {
			return fmt.Errorf("path contains control characters")
		}
	}
	if strings.Contains(p, "..") {
		return fmt.Errorf("path contains ..")
	}
	if !filepath.IsAbs(p) {
		return fmt.Errorf("path must be absolute")
	}
	return nil
}

func validateBaseURLString(raw string) error {
	if raw == "" || strings.TrimSpace(raw) != raw || strings.ContainsAny(raw, " \t\r\n") {
		return fmt.Errorf("url invalid")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return err
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("unsupported scheme")
	}
	if u.Host == "" || u.Hostname() == "" || u.User != nil {
		return fmt.Errorf("invalid host")
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return fmt.Errorf("query/fragment not allowed")
	}
	if !declHostPattern.MatchString(strings.ToLower(u.Hostname())) {
		return fmt.Errorf("invalid hostname")
	}
	return nil
}

func parseBaseURL(raw string) (*url.URL, error) {
	if err := validateBaseURLString(raw); err != nil {
		return nil, err
	}
	return url.Parse(raw)
}

func cleanPackageRel(relPath, suffix string) (string, error) {
	rel := filepath.Clean(filepath.FromSlash(strings.TrimSpace(relPath)))
	if rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", fmt.Errorf("escapes package")
	}
	if suffix != "" && !strings.HasSuffix(rel, suffix) {
		return "", fmt.Errorf("must have %s suffix", suffix)
	}
	return rel, nil
}

func resolveWithinDir(dir, relPath, suffix string) (string, error) {
	rel, err := cleanPackageRel(relPath, suffix)
	if err != nil {
		return "", err
	}
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	realDir, err := filepath.EvalSymlinks(absDir)
	if err != nil {
		return "", err
	}
	realTarget, err := filepath.EvalSymlinks(filepath.Join(realDir, rel))
	if err != nil {
		return "", err
	}
	if err := ensureInsideDir(realDir, realTarget); err != nil {
		return "", err
	}
	info, err := os.Stat(realTarget)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("not a regular file")
	}
	return realTarget, nil
}

func ensureInsideDir(baseDir, target string) error {
	relCheck, err := filepath.Rel(baseDir, target)
	if err != nil || relCheck == "." || relCheck == ".." || strings.HasPrefix(relCheck, ".."+string(filepath.Separator)) {
		return fmt.Errorf("escapes package")
	}
	return nil
}

func readSpecFile(dir, rel, suffix string, category string) ([]byte, error) {
	target, err := resolveWithinDir(dir, rel, suffix)
	if err != nil {
		return nil, newError(category, "%s: %v", rel, err)
	}
	info, err := os.Stat(target)
	if err != nil {
		return nil, newError(category, "%s: %v", rel, err)
	}
	if info.Size() > MaxSpecFileBytes {
		return nil, newError(category, "%s exceeds 4 MiB", rel)
	}
	data, err := os.ReadFile(target)
	if err != nil {
		return nil, newError(category, "%s: %v", rel, err)
	}
	return data, nil
}

func parseAPISpec(data []byte) (*ApiSpec, error) {
	var spec ApiSpec
	if err := decodeStrictJSON(data, &spec, "files", "ir.json"); err != nil {
		return nil, err
	}
	if err := validateAPISpec(&spec); err != nil {
		return nil, err
	}
	return &spec, nil
}

func validateAPISpec(spec *ApiSpec) error {
	if strings.TrimSpace(spec.Title) == "" || strings.TrimSpace(spec.Version) == "" {
		return newError("files", "api spec title/version required")
	}
	if spec.BaseURL != "" {
		if err := validateBaseURLString(spec.BaseURL); err != nil {
			return newError("host", "base_url: %v", err)
		}
	}
	if len(spec.Endpoints) == 0 || len(spec.Endpoints) > MaxEndpoints {
		return newError("files", "endpoint count out of range")
	}
	ids := make([]string, 0, len(spec.Endpoints))
	for id := range spec.Endpoints {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		ep := spec.Endpoints[id]
		if ep.ID != id {
			return newError("files", "endpoint key %q does not match id %q", id, ep.ID)
		}
		if err := validateEndpoint(&ep); err != nil {
			return err
		}
	}
	return nil
}

func validateEndpoint(ep *Endpoint) error {
	if !endpointIDPattern.MatchString(ep.ID) {
		return newError("files", "invalid endpoint id %q", ep.ID)
	}
	if !validMethod(ep.Method) {
		return newError("files", "endpoint %s has invalid method", ep.ID)
	}
	if err := validateEndpointPath(ep); err != nil {
		return err
	}
	if len(ep.Params) > MaxPathParams {
		return newError("files", "endpoint %s has too many params", ep.ID)
	}
	if err := validateEndpointParams(ep); err != nil {
		return err
	}
	if ep.RequestBody != nil {
		if err := validateRequestBody(ep); err != nil {
			return err
		}
	}
	if len(ep.Responses) > 64 {
		return newError("files", "endpoint %s has too many responses", ep.ID)
	}
	for i := range ep.Responses {
		if err := validateResponse(ep.ID, &ep.Responses[i]); err != nil {
			return err
		}
	}
	return nil
}

func validMethod(m HttpMethod) bool {
	switch m {
	case MethodGet, MethodPost, MethodPut, MethodPatch, MethodDelete, MethodHead, MethodOptions:
		return true
	}
	return false
}

func validateEndpointPath(ep *Endpoint) error {
	p := ep.Path
	if p == "" || len(p) > 2048 || !strings.HasPrefix(p, "/") || strings.HasPrefix(p, "//") {
		return newError("files", "endpoint %s path invalid", ep.ID)
	}
	for _, r := range p {
		if r < 0x20 || r == 0x7f || r == ' ' || r == '?' || r == '#' || r == '\\' {
			return newError("files", "endpoint %s path contains forbidden character", ep.ID)
		}
	}
	if strings.Contains(p, "..") {
		return newError("files", "endpoint %s path contains ..", ep.ID)
	}
	return nil
}

func placeholderNames(path string) (map[string]bool, error) {
	out := map[string]bool{}
	rest := path
	for {
		open := strings.IndexByte(rest, '{')
		close := strings.IndexByte(rest, '}')
		if open < 0 && close < 0 {
			break
		}
		if open < 0 || close < 0 || close < open {
			return nil, fmt.Errorf("malformed path template")
		}
		name := rest[open+1 : close]
		if name == "" || strings.ContainsAny(name, "{}") || strings.ContainsAny(name, " \t\r\n") {
			return nil, fmt.Errorf("invalid path parameter")
		}
		if out[name] {
			return nil, fmt.Errorf("duplicate path parameter %q", name)
		}
		out[name] = true
		rest = rest[close+1:]
		if strings.Contains(rest, "}") && !strings.Contains(rest, "{") {
			return nil, fmt.Errorf("malformed path template")
		}
	}
	return out, nil
}

func validateEndpointParams(ep *Endpoint) error {
	placeholders, err := placeholderNames(ep.Path)
	if err != nil {
		return newError("files", "endpoint %s path: %v", ep.ID, err)
	}
	seen := map[string]bool{}
	pathSeen := map[string]bool{}
	for i := range ep.Params {
		param := &ep.Params[i]
		if param.Name == "" || len(param.Name) > 64 || strings.ContainsAny(param.Name, " \t\r\n{}") {
			return newError("files", "endpoint %s invalid param name", ep.ID)
		}
		switch param.Location {
		case "path", "query", "header":
		case "cookie":
			return newError("files", "endpoint %s cookie parameter not allowed", ep.ID)
		default:
			return newError("files", "endpoint %s invalid param location", ep.ID)
		}
		key := param.Location + ":" + param.Name
		if seen[key] {
			return newError("files", "endpoint %s duplicate param %s", ep.ID, key)
		}
		seen[key] = true
		if param.Location == "path" {
			if !param.Required || !placeholders[param.Name] {
				return newError("files", "endpoint %s path param %s mismatch", ep.ID, param.Name)
			}
			pathSeen[param.Name] = true
		}
		if err := validateSchemaRef(&param.Schema, false, 0); err != nil {
			return newError("files", "endpoint %s param %s: %v", ep.ID, param.Name, err)
		}
	}
	for name := range placeholders {
		if !pathSeen[name] {
			return newError("files", "endpoint %s path placeholder {%s} has no param", ep.ID, name)
		}
	}
	return nil
}

func validateRequestBody(ep *Endpoint) error {
	rb := ep.RequestBody
	mediaType, _, err := mime.ParseMediaType(rb.ContentType)
	if err != nil || strings.ToLower(mediaType) != "application/json" {
		return newError("files", "endpoint %s request_body content_type must be application/json", ep.ID)
	}
	if err := validateSchemaRef(&rb.Schema, false, 0); err != nil {
		return newError("files", "endpoint %s request_body schema: %v", ep.ID, err)
	}
	return nil
}

func validateResponse(epID string, r *Response) error {
	if r.Status < 100 || r.Status > 599 {
		return newError("files", "endpoint %s response status invalid", epID)
	}
	if r.ContentType != "" {
		if _, _, err := mime.ParseMediaType(r.ContentType); err != nil {
			return newError("files", "endpoint %s response content_type invalid", epID)
		}
	}
	if r.Schema != nil {
		if err := validateSchemaRef(r.Schema, true, 0); err != nil {
			return newError("files", "endpoint %s response schema: %v", epID, err)
		}
	}
	return nil
}

func validateSchemaRef(ref *SchemaRef, allowLocalRef bool, depth int) error {
	if depth > MaxSchemaDepth {
		return fmt.Errorf("schema nesting too deep")
	}
	if ref.Name == "" || len(ref.Name) > 128 {
		return fmt.Errorf("schema name invalid")
	}
	if len(ref.JSONSchema) == 0 {
		return nil
	}
	var schema any
	if err := json.Unmarshal(ref.JSONSchema, &schema); err != nil {
		return fmt.Errorf("json_schema invalid: %v", err)
	}
	if schema == nil {
		return nil
	}
	if err := validateJSONSchema(schema, allowLocalRef, depth+1); err != nil {
		return err
	}
	if ref.Resolved != nil {
		return validateResolvedSchema(ref.Resolved, allowLocalRef, depth+1)
	}
	return nil
}

func validateResolvedSchema(rs *ResolvedSchema, allowLocalRef bool, depth int) error {
	if depth > MaxSchemaDepth {
		return fmt.Errorf("schema nesting too deep")
	}
	switch rs.Kind {
	case "object", "array", "scalar", "any":
	default:
		return fmt.Errorf("invalid resolved schema kind")
	}
	for name := range rs.Properties {
		prop := rs.Properties[name]
		if err := validateSchemaRef(&prop, allowLocalRef, depth+1); err != nil {
			return err
		}
	}
	if rs.Items != nil {
		if err := validateSchemaRef(rs.Items, allowLocalRef, depth+1); err != nil {
			return err
		}
	}
	return nil
}

func validateJSONSchema(v any, allowLocalRef bool, depth int) error {
	if depth > MaxSchemaDepth {
		return fmt.Errorf("schema nesting too deep")
	}
	m, ok := v.(map[string]any)
	if !ok {
		return fmt.Errorf("schema must be an object")
	}
	for k, val := range m {
		if !allowedSchemaKeywords[k] {
			return fmt.Errorf("unsupported schema keyword %q", k)
		}
		if k == "$ref" {
			s, ok := val.(string)
			if !ok || !allowLocalRef || !strings.HasPrefix(s, "#/") {
				return fmt.Errorf("external or unsupported $ref")
			}
			continue
		}
		if err := validateSchemaKeyword(k, val, allowLocalRef, depth); err != nil {
			return err
		}
	}
	return nil
}

func validateSchemaKeyword(key string, val any, allowLocalRef bool, depth int) error {
	switch key {
	case "properties":
		return validateSchemaProperties(val, allowLocalRef, depth)
	case "items", "not", "additionalProperties":
		return validateSubSchemaOrBool(key, val, allowLocalRef, depth)
	case "oneOf", "anyOf", "allOf":
		return validateSchemaList(key, val, allowLocalRef, depth)
	case "required":
		return validateStringArrayKeyword("required", val)
	case "enum":
		if _, ok := val.([]any); !ok {
			return fmt.Errorf("enum must be an array")
		}
	}
	return nil
}

func validateSchemaProperties(val any, allowLocalRef bool, depth int) error {
	m, ok := val.(map[string]any)
	if !ok {
		return fmt.Errorf("properties must be an object")
	}
	for _, child := range m {
		if err := validateJSONSchema(child, allowLocalRef, depth+1); err != nil {
			return err
		}
	}
	return nil
}

func validateSubSchemaOrBool(key string, val any, allowLocalRef bool, depth int) error {
	if _, ok := val.(bool); ok && key == "additionalProperties" {
		return nil
	}
	return validateJSONSchema(val, allowLocalRef, depth+1)
}

func validateSchemaList(key string, val any, allowLocalRef bool, depth int) error {
	arr, ok := val.([]any)
	if !ok || len(arr) == 0 {
		return fmt.Errorf("%s must be a non-empty array", key)
	}
	for _, child := range arr {
		if err := validateJSONSchema(child, allowLocalRef, depth+1); err != nil {
			return err
		}
	}
	return nil
}

func validateStringArrayKeyword(key string, val any) error {
	arr, ok := val.([]any)
	if !ok {
		return fmt.Errorf("%s must be an array", key)
	}
	for _, item := range arr {
		if _, ok := item.(string); !ok {
			return fmt.Errorf("%s must contain strings", key)
		}
	}
	return nil
}

func parseWorkflowYAML(data []byte) (*Workflow, error) {
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	var wf Workflow
	if err := dec.Decode(&wf); err != nil {
		return nil, newError("workflow", "parse workflow yaml: %v", err)
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return nil, newError("workflow", "workflow has multiple documents")
	}
	return &wf, nil
}

var workflowTypes = map[string]string{
	"string": "string", "str": "string", "integer": "integer", "int": "integer", "long": "integer",
	"number": "number", "float": "number", "double": "number", "decimal": "number",
	"boolean": "boolean", "bool": "boolean", "array": "array", "list": "array",
	"set": "array", "vector": "array", "object": "object", "map": "object",
	"dict": "object", "any": "object",
}

func schemaTypeToMCP(name string) string {
	if v, ok := workflowTypes[strings.ToLower(name)]; ok {
		return v
	}
	return "string"
}

func knownWorkflowType(name string) bool {
	_, ok := workflowTypes[strings.ToLower(name)]
	return ok
}

func MethodMinSideEffect(method HttpMethod) string {
	switch method {
	case MethodGet, MethodHead, MethodOptions:
		return "read_only"
	case MethodPost, MethodPut, MethodPatch:
		return "reversible_write"
	case MethodDelete:
		return "irreversible_write"
	default:
		return "irreversible_write"
	}
}

func SideEffectStrength(label string) int {
	switch label {
	case "read_only":
		return 0
	case "reversible_write":
		return 1
	case "irreversible_write":
		return 2
	default:
		return 3
	}
}

func SensitivityStrength(label string) int {
	switch label {
	case "S1":
		return 1
	case "S2":
		return 2
	case "S3":
		return 3
	default:
		return 4
	}
}

func WorkflowMinSideEffect(wf *Workflow, spec *ApiSpec) string {
	minSideEffect := "read_only"
	for _, step := range wf.Steps {
		ep, ok := spec.Endpoints[step.Endpoint]
		if !ok {
			continue
		}
		required := MethodMinSideEffect(ep.Method)
		if SideEffectStrength(required) > SideEffectStrength(minSideEffect) {
			minSideEffect = required
		}
	}
	return minSideEffect
}

func ValidateWorkflowToolContract(t *ToolDeclaration, wf *Workflow, spec *ApiSpec) error {
	minSideEffect := WorkflowMinSideEffect(wf, spec)
	if SideEffectStrength(t.SideEffect) < SideEffectStrength(minSideEffect) {
		return fmt.Errorf("workflow tool %q side_effect %s is below workflow step maximum %s", t.Name, t.SideEffect, minSideEffect)
	}
	if minSideEffect != "read_only" && SensitivityStrength(t.Sensitivity) < 2 {
		return fmt.Errorf("workflow tool %q write workflow requires sensitivity at least S2", t.Name)
	}
	if t.Workflow != nil && t.Workflow.BoundedExecution && (t.SideEffect == "irreversible_write" || t.Sensitivity == "S3") {
		return fmt.Errorf("workflow tool %q bounded execution forbids S3/irreversible", t.Name)
	}
	return nil
}

func validateWorkflow(wf *Workflow, spec *ApiSpec, maxSteps int) error {
	if strings.TrimSpace(wf.Name) == "" || len(wf.Name) > 256 {
		return newError("workflow", "workflow name required")
	}
	if len(wf.Steps) == 0 || len(wf.Steps) > maxSteps || len(wf.Steps) > MaxStepsHardLimit {
		return newError("workflow", "workflow %q step count out of range", wf.Name)
	}
	inputNames, err := validateWorkflowInputs(wf)
	if err != nil {
		return err
	}
	stepIndex, err := validateWorkflowSteps(wf, spec)
	if err != nil {
		return err
	}
	order, err := workflowOrder(wf)
	if err != nil {
		return err
	}
	pos := map[string]int{}
	for i, step := range order {
		pos[step.Name] = i
	}
	return validateWorkflowRefs(wf, inputNames, stepIndex, pos)
}

func validateWorkflowInputs(wf *Workflow) (map[string]bool, error) {
	if len(wf.Inputs) > 32 {
		return nil, newError("workflow", "workflow %q has too many inputs", wf.Name)
	}
	inputNames := map[string]bool{}
	for i := range wf.Inputs {
		in := &wf.Inputs[i]
		if in.Name == "" || len(in.Name) > 64 || strings.ContainsAny(in.Name, " \t\r\n.") || inputNames[in.Name] {
			return nil, newError("workflow", "workflow %q invalid input name", wf.Name)
		}
		if !knownWorkflowType(in.Type) {
			return nil, newError("workflow", "workflow %q input %q has unsupported type", wf.Name, in.Name)
		}
		inputNames[in.Name] = true
	}
	return inputNames, nil
}

func validateWorkflowSteps(wf *Workflow, spec *ApiSpec) (map[string]int, error) {
	index := map[string]int{}
	for i := range wf.Steps {
		step := &wf.Steps[i]
		if err := validateStepIdentity(step, wf.Name); err != nil {
			return nil, err
		}
		if _, dup := index[step.Name]; dup {
			return nil, newError("workflow", "workflow %q duplicate step %q", wf.Name, step.Name)
		}
		index[step.Name] = i
		ep, ok := spec.Endpoints[step.Endpoint]
		if !ok {
			return nil, newError("workflow", "step %q references unknown endpoint %q", step.Name, step.Endpoint)
		}
		if err := validateStepInputs(&step.Inputs, step, &ep); err != nil {
			return nil, err
		}
	}
	if err := validateDependsOn(wf, index); err != nil {
		return nil, err
	}
	return index, nil
}

func validateStepIdentity(step *WorkflowStep, wfName string) error {
	if step.Name == "" || len(step.Name) > 64 {
		return newError("workflow", "workflow %q step name invalid", wfName)
	}
	if strings.ContainsAny(step.Name, "./\\ \t\r\n") {
		return newError("workflow", "workflow %q invalid step name %q", wfName, step.Name)
	}
	for _, r := range step.Name {
		if r < 0x20 || r == 0x7f {
			return newError("workflow", "workflow %q invalid step name", wfName)
		}
	}
	return nil
}

func validateStepInputs(inputs *StepInputs, step *WorkflowStep, ep *Endpoint) error {
	placeholders, err := placeholderNames(ep.Path)
	if err != nil {
		return newError("workflow", "step %q endpoint path: %v", step.Name, err)
	}
	for name := range inputs.PathParams {
		if !placeholders[name] {
			return newError("workflow", "step %q unknown path param %q", step.Name, name)
		}
	}
	return validateStepRefsSyntax(step)
}

func validateStepRefsSyntax(step *WorkflowStep) error {
	maps := []map[string]string{step.Inputs.PathParams, step.Inputs.Query, step.Inputs.Headers, step.Inputs.Body}
	for _, m := range maps {
		for k, v := range m {
			if k == "" || len(k) > 128 || strings.ContainsAny(k, " \t\r\n") {
				return newError("workflow", "step %q invalid input key", step.Name)
			}
			if _, err := parseInputRef(v); err != nil {
				return newError("workflow", "step %q field %q: %v", step.Name, k, err)
			}
		}
	}
	return nil
}

func validateDependsOn(wf *Workflow, index map[string]int) error {
	for i := range wf.Steps {
		step := &wf.Steps[i]
		seen := map[string]bool{}
		for _, dep := range step.DependsOn {
			if dep == "" || !indexHas(index, dep) || dep == step.Name || seen[dep] {
				return newError("workflow", "workflow %q step %q has invalid depends_on %q", wf.Name, step.Name, dep)
			}
			seen[dep] = true
		}
	}
	return nil
}

func indexHas(index map[string]int, name string) bool {
	_, ok := index[name]
	return ok
}

func workflowOrder(wf *Workflow) ([]*WorkflowStep, error) {
	hasDeps := false
	for i := range wf.Steps {
		if len(wf.Steps[i].DependsOn) > 0 {
			hasDeps = true
			break
		}
	}
	if !hasDeps {
		out := make([]*WorkflowStep, 0, len(wf.Steps))
		for i := range wf.Steps {
			out = append(out, &wf.Steps[i])
		}
		return out, nil
	}
	order, ok := topoOrder(wf)
	if !ok {
		return nil, newError("workflow", "workflow %q has a dependency cycle", wf.Name)
	}
	return order, nil
}

func topoOrder(wf *Workflow) ([]*WorkflowStep, bool) {
	inDegree := map[string]int{}
	idx := map[string]int{}
	for i := range wf.Steps {
		inDegree[wf.Steps[i].Name] = len(wf.Steps[i].DependsOn)
		idx[wf.Steps[i].Name] = i
	}
	ready := []string{}
	for i := range wf.Steps {
		if inDegree[wf.Steps[i].Name] == 0 {
			ready = append(ready, wf.Steps[i].Name)
		}
	}
	sortByStepIndex(ready, idx)
	out := make([]*WorkflowStep, 0, len(wf.Steps))
	for len(ready) > 0 {
		name := ready[len(ready)-1]
		ready = ready[:len(ready)-1]
		out = append(out, &wf.Steps[idx[name]])
		for i := range wf.Steps {
			step := &wf.Steps[i]
			if !containsString(step.DependsOn, name) {
				continue
			}
			inDegree[step.Name]--
			if inDegree[step.Name] == 0 {
				ready = append(ready, step.Name)
			}
		}
		sortByStepIndex(ready, idx)
	}
	return out, len(out) == len(wf.Steps)
}

func sortByStepIndex(names []string, idx map[string]int) {
	sort.Slice(names, func(i, j int) bool { return idx[names[i]] < idx[names[j]] })
}

func containsString(list []string, target string) bool {
	for _, s := range list {
		if s == target {
			return true
		}
	}
	return false
}

func validateWorkflowRefs(wf *Workflow, inputNames map[string]bool, stepIndex map[string]int, pos map[string]int) error {
	for i := range wf.Steps {
		step := &wf.Steps[i]
		maps := []map[string]string{step.Inputs.PathParams, step.Inputs.Query, step.Inputs.Headers, step.Inputs.Body}
		for _, m := range maps {
			if err := validateWorkflowRefMap(step, m, inputNames, stepIndex, pos); err != nil {
				return err
			}
		}
	}
	return nil
}

func validateWorkflowRefMap(step *WorkflowStep, m map[string]string, inputNames map[string]bool, stepIndex map[string]int, pos map[string]int) error {
	for k, v := range m {
		ref, err := parseInputRef(v)
		if err != nil {
			return newError("workflow", "step %q field %q: %v", step.Name, k, err)
		}
		switch ref.Kind {
		case refInput:
			if !inputNames[ref.Name] {
				return newError("workflow", "step %q references unknown input %q", step.Name, ref.Name)
			}
		case refStep:
			if !indexHas(stepIndex, ref.Step) {
				return newError("workflow", "step %q references unknown step %q", step.Name, ref.Step)
			}
			if pos[ref.Step] >= pos[step.Name] {
				return newError("workflow", "step %q references step %q not executed before it", step.Name, ref.Step)
			}
		}
	}
	return nil
}

func generateAutoWorkflow(ep *Endpoint) *Workflow {
	name := ep.Summary
	if name == "" {
		name = ep.OperationID
	}
	if name == "" {
		name = ep.ID
	}
	inputs := []WorkflowInput{}
	seen := map[string]bool{}
	for _, p := range ep.Params {
		if seen[p.Name] {
			continue
		}
		seen[p.Name] = true
		inputs = append(inputs, WorkflowInput{Name: p.Name, Type: schemaTypeToMCP(p.Schema.Name), Description: p.Description})
	}
	if ep.RequestBody != nil && !seen["body"] {
		seen["body"] = true
		inputs = append(inputs, WorkflowInput{Name: "body", Type: "object", Description: "请求体（" + ep.RequestBody.Schema.Name + "）"})
	}
	pathParams := map[string]string{}
	query := map[string]string{}
	headers := map[string]string{}
	body := map[string]string{}
	if ep.RequestBody != nil {
		body["_raw"] = "$input.body"
	}
	for _, p := range ep.Params {
		ref := "$input." + p.Name
		switch p.Location {
		case "path":
			pathParams[p.Name] = ref
		case "query":
			query[p.Name] = ref
		case "header":
			headers[p.Name] = ref
		}
	}
	return &Workflow{
		Name: name, Description: string(ep.Method) + " " + ep.Path, Inputs: inputs,
		Steps: []WorkflowStep{{
			Name: "call", Endpoint: ep.ID,
			Inputs: StepInputs{PathParams: pathParams, Query: query, Headers: headers, Body: body},
		}},
	}
}

func buildWorkflowMap(spec *ApiSpec, userWorkflows map[string]*Workflow) (map[string]*Workflow, error) {
	all := map[string]*Workflow{}
	for name, wf := range userWorkflows {
		all[name] = wf
	}
	autoNames := map[string]bool{}
	ids := make([]string, 0, len(spec.Endpoints))
	for id := range spec.Endpoints {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		ep := spec.Endpoints[id]
		auto := generateAutoWorkflow(&ep)
		if _, ok := all[auto.Name]; ok {
			if _, isUser := userWorkflows[auto.Name]; isUser {
				continue
			}
			return nil, newError("workflow", "duplicate auto workflow name %q", auto.Name)
		}
		if autoNames[auto.Name] {
			return nil, newError("workflow", "duplicate auto workflow name %q", auto.Name)
		}
		autoNames[auto.Name] = true
		all[auto.Name] = auto
	}
	return all, nil
}

func validateCLISpecSpec(spec *CliSpec) error {
	if len(spec.Tools) == 0 || len(spec.Tools) > MaxCLITools {
		return newError("cli", "cli tool count out of range")
	}
	seen := map[string]bool{}
	for i := range spec.Tools {
		tool := &spec.Tools[i]
		if err := validateCLITool(tool); err != nil {
			return err
		}
		if seen[tool.Name] {
			return newError("cli", "duplicate cli tool %q", tool.Name)
		}
		seen[tool.Name] = true
	}
	return nil
}

func validateCLITool(tool *CliTool) error {
	if err := validateCLICommandHead(tool); err != nil {
		return err
	}
	if err := validateCLIArgList(tool); err != nil {
		return err
	}
	return validateCLIOutput(tool)
}

func validateCLICommandHead(tool *CliTool) error {
	if tool.Name == "" || len(tool.Name) > 128 || strings.TrimSpace(tool.Name) != tool.Name {
		return newError("cli", "invalid cli tool name")
	}
	if tool.Command == "" || len(tool.Command) > 512 || strings.ContainsAny(tool.Command, " \t\r\n\x00") {
		return newError("cli", "cli tool %q invalid command", tool.Name)
	}
	if len(tool.Subcommand) > 32 {
		return newError("cli", "cli tool %q too many subcommands", tool.Name)
	}
	for _, s := range tool.Subcommand {
		if s == "" || len(s) > 128 || strings.ContainsAny(s, " \t\r\n\x00") {
			return newError("cli", "cli tool %q invalid subcommand", tool.Name)
		}
	}
	return nil
}

func validateCLIArgList(tool *CliTool) error {
	if len(tool.Args) > 64 {
		return newError("cli", "cli tool %q too many args", tool.Name)
	}
	names := map[string]bool{}
	for i := range tool.Args {
		if err := validateCLIArg(tool, &tool.Args[i]); err != nil {
			return err
		}
		if names[tool.Args[i].Name] {
			return newError("cli", "cli tool %q duplicate arg %q", tool.Name, tool.Args[i].Name)
		}
		names[tool.Args[i].Name] = true
	}
	return nil
}

func validateCLIArg(tool *CliTool, arg *CliArg) error {
	if !argNamePattern.MatchString(arg.Name) {
		return newError("cli", "cli tool %q invalid arg name %q", tool.Name, arg.Name)
	}
	if arg.Flag != "" && !flagPattern.MatchString(arg.Flag) {
		return newError("cli", "cli tool %q arg %q invalid flag", tool.Name, arg.Name)
	}
	if arg.Shorthand != "" && (!shorthandPattern.MatchString(arg.Shorthand) || arg.Flag == "") {
		return newError("cli", "cli tool %q arg %q invalid shorthand", tool.Name, arg.Name)
	}
	if arg.Position != nil && (arg.Flag != "" || *arg.Position < 0 || *arg.Position > 63) {
		return newError("cli", "cli tool %q arg %q position conflicts", tool.Name, arg.Name)
	}
	if arg.Flag == "" && arg.Position == nil {
		return newError("cli", "cli tool %q arg %q must declare flag or position", tool.Name, arg.Name)
	}
	if err := validateSchemaRef(&arg.Schema, false, 0); err != nil {
		return newError("cli", "cli tool %q arg %q schema: %v", tool.Name, arg.Name, err)
	}
	return nil
}

func validateCLIOutput(tool *CliTool) error {
	switch tool.Output {
	case "", CliOutputJSON, CliOutputText, CliOutputYAML, CliOutputNone:
		return nil
	default:
		return newError("cli", "cli tool %q unsupported output type", tool.Name)
	}
}

func jsonNumberString(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case json.Number:
		return t.String()
	case float64:
		return strconv.FormatFloat(t, 'f', -1, 64)
	case bool:
		return strconv.FormatBool(t)
	case nil:
		return ""
	default:
		raw, _ := json.Marshal(t)
		return string(raw)
	}
}

func normalizeSHA256(s string) string {
	s = strings.TrimSpace(strings.ToLower(s))
	return strings.TrimPrefix(s, "sha256:")
}
