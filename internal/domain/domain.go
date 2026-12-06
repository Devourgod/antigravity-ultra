package domain

import "time"

const (
	ThreadCoordinator = "coordinator"
	ThreadSession     = "session"
)

const (
	ModeWork     = "work"
	ModeVerify   = "verify"
	ModeReadOnly = "readonly"
)

const (
	StatusQueued            = "queued"
	StatusRunning           = "running"
	StatusWaitingDecision   = "waiting_decision"
	StatusWaitingPermission = "waiting_permission"
	StatusWaitingMerge      = "waiting_merge"
	StatusBlocked           = "blocked"
	StatusCompleted         = "completed"
	StatusFailed            = "failed"
	StatusCancelled         = "cancelled"
)

const (
	ResolutionOpen     = "open"
	ResolutionResolved = "resolved"
)

const (
	ProjectKindRegular = "project"
	ProjectKindStudio  = "studio"
	StudioProjectID    = "prj_studio_hq"
	LocalNodeID        = "local"
)

// Active reports whether a thread still represents open / in-flight work.
func Active(status string) bool {
	switch status {
	case StatusQueued, StatusRunning, StatusWaitingDecision, StatusWaitingPermission, StatusWaitingMerge, StatusBlocked:
		return true
	}
	return false
}

type Project struct {
	ID                  string            `json:"id"`
	Name                string            `json:"name"`
	Root                string            `json:"root"`
	Goal                string            `json:"goal"`
	Instructions        string            `json:"instructions"`
	Kind                string            `json:"kind,omitempty"`      // project | studio
	InheritGlobalMemory bool              `json:"inheritGlobalMemory"` // whether regular project inherits Studio HQ global memories
	LastSeq             int64             `json:"lastSeq"`
	HomeNode            string            `json:"homeNode"`
	NodeRoots           map[string]string `json:"nodeRoots,omitempty"` // nodeId -> local directory path on that node
	MyRole              string            `json:"myRole,omitempty"`    // admin | member | viewer
	CreatedAt           time.Time         `json:"createdAt"`
}

type Thread struct {
	ID           string     `json:"id"`
	ProjectID    string     `json:"projectId"`
	Kind         string     `json:"kind"` // coordinator | session
	ParentID     string     `json:"parentId,omitempty"`
	Title        string     `json:"title"`
	Mode         string     `json:"mode"` // work | verify | readonly
	Status       string     `json:"status"`
	Resolution   string     `json:"resolution"`
	ExecMode     string     `json:"execMode,omitempty"` // direct | worktree
	WorkspaceRef string     `json:"workspaceRef,omitempty"`
	CLISessionID string     `json:"-"`
	NodeID       string     `json:"nodeId,omitempty"` // "local" or remote node id (nd_xxx)
	Engine       string     `json:"engine,omitempty"` // "" (node default) | agy | claude | gemini-cli
	Model        string     `json:"model,omitempty"`
	CreatedAt    time.Time  `json:"createdAt"`
	UpdatedAt    time.Time  `json:"updatedAt"`
	ClosedAt     *time.Time `json:"closedAt,omitempty"`
}

type Turn struct {
	ID               string     `json:"id"`
	ThreadID         string     `json:"threadId"`
	Seq              int        `json:"seq"`
	State            string     `json:"state"`
	Model            string     `json:"model,omitempty"`
	PromptTokens     int        `json:"promptTokens,omitempty"`
	CompletionTokens int        `json:"completionTokens,omitempty"`
	StartRowID       int64      `json:"-"`
	StartedAt        time.Time  `json:"startedAt"`
	EndedAt          *time.Time `json:"endedAt,omitempty"`
}

type Event struct {
	ID        string    `json:"id"`
	ProjectID string    `json:"projectId"`
	Seq       int64     `json:"seq"`
	ThreadID  string    `json:"threadId,omitempty"`
	TurnID    string    `json:"turnId,omitempty"`
	Type      string    `json:"type"`
	Payload   string    `json:"payload"`
	At        time.Time `json:"at"`
}

type Message struct {
	RowID       int64     `json:"rowId,omitempty"`
	ID          string    `json:"id"`
	ProjectID   string    `json:"projectId"`
	ThreadID    string    `json:"threadId"`
	Role        string    `json:"role"` // user | assistant | system
	Kind        string    `json:"kind"` // chat | report | note | dispatch | decision | permission
	Body        string    `json:"body"`
	Reasoning   string    `json:"reasoning,omitempty"`
	Refs        string    `json:"refs"`
	Attachments string    `json:"attachments,omitempty"`
	AuthorName  string    `json:"authorName,omitempty"`
	DurationMs  int64     `json:"durationMs,omitempty"`
	At          time.Time `json:"at"`
}

// ActivitySummary holds compact aggregate counts for a thread's execution trace
// so public clients don't have to download hundreds of KB of tool stdout up front.
type ActivitySummary struct {
	Total       int    `json:"total"`
	Running     int    `json:"running"`
	Done        int    `json:"done"`
	Error       int    `json:"error"`
	Read        int    `json:"read"`
	Edit        int    `json:"edit"`
	Command     int    `json:"command"`
	Search      int    `json:"search"`
	MCP         int    `json:"mcp"`
	LatestTitle string `json:"latestTitle,omitempty"`
	LatestKind  string `json:"latestKind,omitempty"`
}

// Activity records a structured real-time step emitted by the ACP CLI executor
// (tool call, file read/edit, shell command, MCP call, or thought summary).
type Activity struct {
	ID            string     `json:"id"`
	ProjectID     string     `json:"projectId"`
	ThreadID      string     `json:"threadId"`
	TurnID        string     `json:"turnId,omitempty"`
	ExternalID    string     `json:"externalId"`
	Kind          string     `json:"kind"`   // read | edit | command | search | mcp | thought | plan | other
	Title         string     `json:"title"`
	Status        string     `json:"status"` // running | done | error
	InputSummary  string     `json:"inputSummary,omitempty"`
	OutputSummary string     `json:"outputSummary,omitempty"`
	Locations     string     `json:"locations,omitempty"` // JSON array of file paths
	StartedAt     time.Time  `json:"startedAt"`
	EndedAt       *time.Time `json:"endedAt,omitempty"`
}

type Todo struct {
	ID        string    `json:"id"`
	ThreadID  string    `json:"threadId"`
	Text      string    `json:"text"`
	Status    string    `json:"status"` // pending | active | done
	Ord       int       `json:"ord"`
	UpdatedAt time.Time `json:"updatedAt"`
}

type DecisionOption struct {
	ID     string `json:"id"`
	Label  string `json:"label"`
	Detail string `json:"detail,omitempty"`
}

type Decision struct {
	ID        string     `json:"id"`
	ProjectID string     `json:"projectId"`
	ThreadID  string     `json:"threadId"`
	Question  string     `json:"question"`
	Options   string     `json:"options"`
	Chosen    string     `json:"chosen"`
	Status    string     `json:"status"` // pending | decided | superseded
	CreatedAt time.Time  `json:"createdAt"`
	DecidedAt *time.Time `json:"decidedAt,omitempty"`
}

type PermissionOption struct {
	OptionID string `json:"optionId"`
	Name     string `json:"name"`
	Kind     string `json:"kind"` // allow_once | allow_always | reject_once | reject_always
}

// Permission records a live ACP session/request_permission gate that waits for
// user confirmation on protected paths or external/high-risk operations.
type Permission struct {
	ID           string     `json:"id"`
	ProjectID    string     `json:"projectId"`
	ThreadID     string     `json:"threadId"`
	ToolCallID   string     `json:"toolCallId,omitempty"`
	Title        string     `json:"title"`
	Kind         string     `json:"kind"`
	Detail       string     `json:"detail,omitempty"`
	Options      string     `json:"options"` // JSON []PermissionOption
	ChosenOption string     `json:"chosenOption,omitempty"`
	Status       string     `json:"status"` // pending | decided | cancelled
	CreatedAt    time.Time  `json:"createdAt"`
	DecidedAt    *time.Time `json:"decidedAt,omitempty"`
}

type Artifact struct {
	ID             string    `json:"id"`
	ProjectID      string    `json:"projectId"`
	ThreadID       string    `json:"threadId"`
	Kind           string    `json:"kind"` // html | markdown | file | diff
	Name           string    `json:"name"`
	Preview        string    `json:"preview,omitempty"`
	CurrentVersion int       `json:"currentVersion"`
	CreatedAt      time.Time `json:"createdAt"`
	UpdatedAt      time.Time `json:"updatedAt"`
}

type ArtifactVersion struct {
	ArtifactID string    `json:"artifactId"`
	Version    int       `json:"version"`
	BlobRef    string    `json:"blobRef"`
	BuildState string    `json:"buildState"`
	CreatedAt  time.Time `json:"createdAt"`
}

type Memory struct {
	ID             string     `json:"id"`
	ProjectID      string     `json:"projectId"`
	Kind           string     `json:"kind"` // topic | preference
	Path           string     `json:"path"`
	Title          string     `json:"title"`
	AppliesWhen    string     `json:"appliesWhen"`
	Summary        string     `json:"summary,omitempty"`
	Status         string     `json:"status"`
	CurrentVersion int        `json:"currentVersion"`
	Pinned         bool       `json:"pinned"`
	Reinforce      int        `json:"reinforce"`
	Source         string     `json:"source"` // user | ai
	UseCount       int        `json:"useCount"`
	LastUsedAt     *time.Time `json:"lastUsedAt,omitempty"`
	UpdatedAt      time.Time  `json:"updatedAt"`
}

type MemoryVersion struct {
	MemoryID   string    `json:"memoryId"`
	Version    int       `json:"version"`
	Body       string    `json:"body"`
	SourceRefs string    `json:"sourceRefs"`
	Author     string    `json:"author"`
	CreatedAt  time.Time `json:"createdAt"`
}

type MemoryChange struct {
	ID        string    `json:"id"`
	ProjectID string    `json:"projectId"`
	Summary   string    `json:"summary"`
	Ops       string    `json:"ops"`
	Applied   bool      `json:"applied"`
	CreatedAt time.Time `json:"createdAt"`
}

type Job struct {
	ID        string
	ProjectID string
	Kind      string
	Ref       string
	Payload   string
	Attempts  int
}

type Upload struct {
	ID        string    `json:"id"`
	ProjectID string    `json:"projectId"`
	Path      string    `json:"path"`
	Mime      string    `json:"mime"`
	Name      string    `json:"name"`
	Size      int64     `json:"size"`
	CreatedAt time.Time `json:"createdAt"`
}

type Attachment struct {
	ID   string `json:"id"`
	URL  string `json:"url"`
	Mime string `json:"mime"`
	Name string `json:"name"`
	Size int64  `json:"size,omitempty"`
}

type DiffFile struct {
	Path      string `json:"path"`
	Status    string `json:"status"` // M | A | D | R | ?
	Additions int    `json:"additions"`
	Deletions int    `json:"deletions"`
	Patch     string `json:"patch"`
}

type ThreadDiff struct {
	ExecMode     string     `json:"execMode"`
	Branch       string     `json:"branch,omitempty"`
	WorktreePath string     `json:"worktreePath,omitempty"`
	PreviewPath  string     `json:"previewPath,omitempty"`
	Clean        bool       `json:"clean"`
	Additions    int        `json:"additions"`
	Deletions    int        `json:"deletions"`
	Files        []DiffFile `json:"files"`
	Summary      string     `json:"summary,omitempty"`
}

const (
	UserRoleAdmin = "admin"
	UserRoleUser  = "user"
)

const (
	ProjectRoleAdmin  = "admin"
	ProjectRoleMember = "member"
	ProjectRoleViewer = "viewer"
)

type User struct {
	ID          string    `json:"id"`
	Username    string    `json:"username"`
	DisplayName string    `json:"displayName"`
	Role        string    `json:"role"` // admin | user
	Disabled    bool      `json:"disabled"`
	CreatedAt   time.Time `json:"createdAt"`
	UpdatedAt   time.Time `json:"updatedAt"`
}

type ProjectMember struct {
	ProjectID   string    `json:"projectId"`
	UserID      string    `json:"userId"`
	Username    string    `json:"username"`
	DisplayName string    `json:"displayName"`
	UserRole    string    `json:"userRole"`
	Role        string    `json:"role"` // member | viewer
	CreatedAt   time.Time `json:"createdAt"`
}

type InviteProjectGrant struct {
	ProjectID   string `json:"projectId"`
	ProjectName string `json:"projectName,omitempty"`
	Role        string `json:"role"` // member | viewer
}

type Invite struct {
	ID        string               `json:"id"`
	Role      string               `json:"role"` // admin | user
	Projects  []InviteProjectGrant `json:"projects"`
	CreatedBy string               `json:"createdBy,omitempty"`
	Note      string               `json:"note,omitempty"`
	ExpiresAt time.Time            `json:"expiresAt"`
	UsedBy    string               `json:"usedBy,omitempty"`
	UsedAt    *time.Time           `json:"usedAt,omitempty"`
	CreatedAt time.Time            `json:"createdAt"`
}

type ModelOption struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type EngineStatus struct {
	Engine       string        `json:"engine"`
	Available    bool          `json:"available"`
	Binary       string        `json:"binary,omitempty"`
	ResolvedPath string        `json:"resolvedPath,omitempty"`
	FallbackNpx  bool          `json:"fallbackNpx,omitempty"`
	Models       []ModelOption `json:"models,omitempty"`
}

// Node is a registered remote worker machine stored in SQLite.
type Node struct {
	ID                 string     `json:"id"`
	Name               string     `json:"name"`
	OS                 string     `json:"os"`
	Arch               string     `json:"arch"`
	Hostname           string     `json:"hostname,omitempty"`
	EnginesJSON        string     `json:"-"`
	AllowedEnginesJSON string     `json:"-"`
	DefaultEngine      string     `json:"defaultEngine"`
	WorkspaceRoot      string     `json:"workspaceRoot,omitempty"`
	LastSeenAt         *time.Time `json:"lastSeenAt,omitempty"`
	CreatedAt          time.Time  `json:"createdAt"`
}

// NodeInfo is the merged API view combining DB metadata, live NodeHub online state,
// and the built-in virtual "local" Hub node.
type NodeInfo struct {
	ID              string         `json:"id"`
	Name            string         `json:"name"`
	IsLocal         bool           `json:"isLocal"`
	Online          bool           `json:"online"`
	OS              string         `json:"os"`
	Arch            string         `json:"arch"`
	Hostname        string         `json:"hostname,omitempty"`
	Engines         []EngineStatus `json:"engines"`
	AllowedEngines  []string       `json:"allowedEngines,omitempty"`
	DefaultEngine   string         `json:"defaultEngine"`
	WorkspaceRoot   string         `json:"workspaceRoot,omitempty"`
	BinarySHA256    string         `json:"binarySha256,omitempty"`
	UpdateAvailable bool           `json:"updateAvailable,omitempty"`
	RunningTurns    int            `json:"runningTurns"`
	LastSeenAt      *time.Time     `json:"lastSeenAt,omitempty"`
	CreatedAt       *time.Time     `json:"createdAt,omitempty"`
}
