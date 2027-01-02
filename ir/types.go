package ir

import "encoding/json"

type HttpMethod string

const (
	MethodGet     HttpMethod = "GET"
	MethodPost    HttpMethod = "POST"
	MethodPut     HttpMethod = "PUT"
	MethodPatch   HttpMethod = "PATCH"
	MethodDelete  HttpMethod = "DELETE"
	MethodHead    HttpMethod = "HEAD"
	MethodOptions HttpMethod = "OPTIONS"
)

type ApiSpec struct {
	Title       string              `json:"title"`
	Version     string              `json:"version"`
	Description string              `json:"description,omitempty"`
	BaseURL     string              `json:"base_url,omitempty"`
	Domains     []Domain            `json:"domains"`
	Endpoints   map[string]Endpoint `json:"endpoints"`
}

type Domain struct {
	Name        string   `json:"name"`
	Description string   `json:"description,omitempty"`
	EndpointIDs []string `json:"endpoint_ids"`
}

type Endpoint struct {
	ID          string       `json:"id"`
	Domain      string       `json:"domain"`
	Method      HttpMethod   `json:"method"`
	Path        string       `json:"path"`
	OperationID string       `json:"operation_id,omitempty"`
	Summary     string       `json:"summary,omitempty"`
	Description string       `json:"description,omitempty"`
	Tags        []string     `json:"tags"`
	Params      []Param      `json:"params"`
	RequestBody *RequestBody `json:"request_body,omitempty"`
	Responses   []Response   `json:"responses"`
	Deprecated  bool         `json:"deprecated"`
}

type Param struct {
	Name        string    `json:"name"`
	Location    string    `json:"location"`
	Required    bool      `json:"required"`
	Description string    `json:"description,omitempty"`
	Schema      SchemaRef `json:"schema"`
}

type RequestBody struct {
	Required    bool      `json:"required"`
	ContentType string    `json:"content_type"`
	Schema      SchemaRef `json:"schema"`
}

type Response struct {
	Status      int        `json:"status"`
	Description string     `json:"description,omitempty"`
	ContentType string     `json:"content_type,omitempty"`
	Schema      *SchemaRef `json:"schema,omitempty"`
}

type SchemaRef struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	JSONSchema  json.RawMessage `json:"json_schema"`
	Resolved    *ResolvedSchema `json:"resolved,omitempty"`
}

type ResolvedSchema struct {
	Kind       string               `json:"kind"`
	Properties map[string]SchemaRef `json:"properties"`
	Required   []string             `json:"required"`
	Items      *SchemaRef           `json:"items,omitempty"`
	Recursive  bool                 `json:"recursive"`
}

type Workflow struct {
	Name        string          `json:"name" yaml:"name"`
	Description string          `json:"description,omitempty" yaml:"description,omitempty"`
	Inputs      []WorkflowInput `json:"inputs" yaml:"inputs"`
	Steps       []WorkflowStep  `json:"steps" yaml:"steps"`
}

type WorkflowInput struct {
	Name        string `json:"name" yaml:"name"`
	Type        string `json:"type" yaml:"type"`
	Description string `json:"description,omitempty" yaml:"description,omitempty"`
	Default     any    `json:"default,omitempty" yaml:"default,omitempty"`
}

type WorkflowStep struct {
	Name        string     `json:"name" yaml:"name"`
	Description string     `json:"description,omitempty" yaml:"description,omitempty"`
	Endpoint    string     `json:"endpoint" yaml:"endpoint"`
	DependsOn   []string   `json:"depends_on" yaml:"depends_on,omitempty"`
	Inputs      StepInputs `json:"inputs" yaml:"inputs,omitempty"`
}

type StepInputs struct {
	PathParams map[string]string `json:"path_params" yaml:"path_params,omitempty"`
	Query      map[string]string `json:"query" yaml:"query,omitempty"`
	Headers    map[string]string `json:"headers" yaml:"headers,omitempty"`
	Body       map[string]string `json:"body" yaml:"body,omitempty"`
}

type CliSpec struct {
	Tools []CliTool `json:"tools"`
}

type CliTool struct {
	Name        string        `json:"name"`
	Description string        `json:"description,omitempty"`
	Command     string        `json:"command"`
	Subcommand  []string      `json:"subcommand"`
	Args        []CliArg      `json:"args"`
	Output      CliOutputType `json:"output"`
}

type CliArg struct {
	Name        string    `json:"name"`
	Description string    `json:"description,omitempty"`
	Flag        string    `json:"flag,omitempty"`
	Shorthand   string    `json:"shorthand,omitempty"`
	Position    *int      `json:"position,omitempty"`
	Required    bool      `json:"required"`
	Default     any       `json:"default,omitempty"`
	Schema      SchemaRef `json:"schema"`
	Repeatable  bool      `json:"repeatable"`
}

type CliOutputType string

const (
	CliOutputJSON CliOutputType = "json"
	CliOutputText CliOutputType = "text"
	CliOutputYAML CliOutputType = "yaml"
	CliOutputNone CliOutputType = "none"
)
