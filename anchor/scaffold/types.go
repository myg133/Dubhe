package scaffold

type Options struct {
	Kind              string
	Template          string
	ID                string
	System            string
	Dept              string
	Out               string
	Module            string
	Spec              string
	BaseURL           string
	SQLTemplates      string
	CLICommands       string
	Port              int
	WithDesktop       bool
	WithDesktopInput  bool
	AggregateByTag    bool
	ResponseWhitelist bool
	Shadow            bool
	Force             bool
	DryRun            bool
	JSON              bool
}

type ExitError struct {
	Code    int
	Message string
}

func (e *ExitError) Error() string {
	return e.Message
}

type ToolDef struct {
	Name              string         `json:"name"`
	Description       string         `json:"description"`
	InputSchema       map[string]any `json:"inputSchema"`
	Annotations       map[string]any `json:"annotations,omitempty"`
	Kind              string         `json:"kind"`
	Method            string         `json:"method,omitempty"`
	Path              string         `json:"path,omitempty"`
	Params            []ParamDef     `json:"params,omitempty"`
	BodyFields        []string       `json:"body_fields,omitempty"`
	RequiredBody      []string       `json:"required_body,omitempty"`
	CredentialEnv     string         `json:"credential_env,omitempty"`
	CredentialHeader  string         `json:"credential_header,omitempty"`
	CredentialPrefix  string         `json:"credential_prefix,omitempty"`
	ReadOnly          bool           `json:"read_only,omitempty"`
	ResponseWhitelist bool           `json:"response_whitelist,omitempty"`
	ResponseFields    []string       `json:"response_fields,omitempty"`
}

type ParamDef struct {
	Name     string   `json:"name"`
	In       string   `json:"in"`
	Required bool     `json:"required"`
	Type     string   `json:"type,omitempty"`
	Enum     []string `json:"enum,omitempty"`
}

type ToolContract struct {
	Permissions []string
	Sensitivity string
	Rollback    string
	SideEffect  string
	Idempotent  bool
	Tags        []string
	Approval    string
	Bounds      map[string]any
}

type SkillStep struct {
	Tool           string
	Params         map[string]any
	Reason         string
	ExpectedImpact string
}

type SkillDraft struct {
	SkillID          string
	Version          string
	Name             string
	Purpose          string
	Summary          string
	Inputs           string
	Outputs          string
	SideEffects      string
	Permissions      []string
	Sensitivity      string
	BoundTools       []string
	Category         string
	Tags             []string
	AllowedProcesses []string
	ProcedureParams  map[string]any
	ProcedureSteps   []SkillStep
	SkillMD          string
	Confirmed        bool
	Draft            bool
	Approval         string
	Bounds           map[string]any
}

type TemplateSpec struct {
	ID            string
	Kind          string
	Description   string
	Source        SourceSpec
	PolicyLists   map[string][]string
	DeployVariant string
}

type SourceSpec struct {
	Source        string
	Kind          string
	SchemaID      string
	SchemaVersion string
	Priority      string
	Sensitivity   string
	QuotaPerMin   int
	IntervalMs    int64
	Units         []string
}

type Result struct {
	OK          bool     `json:"ok"`
	AnchorID    string   `json:"anchor_id"`
	Template    string   `json:"template"`
	Dir         string   `json:"dir"`
	Files       []string `json:"files"`
	Port        int      `json:"mcp_port"`
	HealthPort  int      `json:"health_port"`
	Warnings    []string `json:"warnings,omitempty"`
	SelfCheck   string   `json:"self_check,omitempty"`
	DraftSkills int      `json:"draft_skills,omitempty"`
}
