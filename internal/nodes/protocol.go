package nodes

import (
	"encoding/json"
	"errors"
	"fmt"

	"agu/internal/acp"
	"agu/internal/executor"
)

// Envelope message types between remote agent (Node) and AGU central server (Hub).
const (
	// Node -> Hub
	MsgHello          = "hello"
	MsgHeartbeat      = "heartbeat"
	MsgTurnSessionID  = "turn.session_id"
	MsgTurnDelta      = "turn.delta"
	MsgTurnTool       = "turn.tool"
	MsgTurnPlan       = "turn.plan"
	MsgTurnPermission = "turn.permission"
	MsgTurnDone       = "turn.done"

	// Hub -> Node (and bidirectional keepalive)
	MsgHelloAck        = "hello.ack"
	MsgPing            = "ping"
	MsgPong            = "pong"
	MsgTurnStart       = "turn.start"
	MsgTurnCancel      = "turn.cancel"
	MsgPermissionReply = "permission.reply"
	MsgNodeUpdate      = "node.update"
)

// Delta kinds carried by TurnDeltaPayload.
const (
	DeltaText      = "text"
	DeltaThought   = "thought"
	DeltaTextReset = "text_reset"
	DeltaFocus     = "focus"
	DeltaStderr    = "stderr"
)

// NodeTokenHeader is the HTTP header carrying a remote node's scoped token.
const NodeTokenHeader = "X-AGU-Node-Token"

var (
	// ErrNodeOffline is returned when dispatching a turn to a node with no active WS session.
	ErrNodeOffline = errors.New("远程节点离线，请确认该电脑已运行 agu agent")
	// ErrNodeDisconnected is returned to in-flight turns when the remote node drops mid-turn.
	ErrNodeDisconnected = errors.New("远程节点连接在任务执行期间断开，任务已中止")
	// ErrHubClosed is returned when the central node hub is shutting down.
	ErrHubClosed = errors.New("节点调度中心已关闭")
)

// Envelope wraps every JSON WebSocket frame exchanged between Hub and Node.
type Envelope struct {
	MsgType   string          `json:"type"`
	TurnID    string          `json:"turnId,omitempty"`
	RequestID string          `json:"requestId,omitempty"`
	Payload   json.RawMessage `json:"payload,omitempty"`
}

// NodeHello is sent by a remote agent immediately after WebSocket connect.
type NodeHello struct {
	Name          string                  `json:"name,omitempty"`
	OS            string                  `json:"os"`
	Arch          string                  `json:"arch"`
	Hostname      string                  `json:"hostname,omitempty"`
	Version       string                  `json:"version,omitempty"`
	BinarySHA256  string                  `json:"binarySha256,omitempty"`
	Engines       []executor.EngineStatus `json:"engines,omitempty"`
	DefaultEngine string                  `json:"defaultEngine,omitempty"`
	WorkspaceRoot string                  `json:"workspaceRoot,omitempty"`
	ProjectRoots  map[string]string       `json:"projectRoots,omitempty"`
}

// HelloAck is sent by the Hub in response to NodeHello.
type HelloAck struct {
	NodeID          string `json:"nodeId"`
	NodeName        string `json:"nodeName"`
	TargetSHA256    string `json:"targetSha256,omitempty"`
	UpdateAvailable bool   `json:"updateAvailable,omitempty"`
}

// NodeUpdatePayload instructs a connected remote agent to self-update when idle.
type NodeUpdatePayload struct {
	TargetSHA256 string `json:"targetSha256"`
}

// NodeHeartbeat reports periodic liveness and active turn count from a Node.
type NodeHeartbeat struct {
	RunningTurns int `json:"runningTurns"`
}

// TurnStartPayload asks a Node to execute a single agent turn.
type TurnStartPayload struct {
	TurnID  string               `json:"turnId"`
	Request executor.TurnRequest `json:"request"`
}

// TurnCancelPayload requests cancellation of a running turn on a Node.
type TurnCancelPayload struct {
	TurnID string `json:"turnId"`
}

// TurnSessionIDPayload reports a newly created or resumed CLI session ID.
type TurnSessionIDPayload struct {
	TurnID    string `json:"turnId"`
	SessionID string `json:"sessionId"`
}

// TurnDeltaPayload streams incremental text, thought, reset, focus, or stderr updates.
type TurnDeltaPayload struct {
	TurnID string `json:"turnId"`
	Kind   string `json:"kind"` // text | thought | text_reset | focus | stderr
	Text   string `json:"text,omitempty"`
}

// TurnToolPayload streams structured tool execution updates.
type TurnToolPayload struct {
	TurnID string         `json:"turnId"`
	Update acp.ToolUpdate `json:"update"`
}

// TurnPlanPayload streams the latest plan/todo entries.
type TurnPlanPayload struct {
	TurnID  string          `json:"turnId"`
	Entries []acp.PlanEntry `json:"entries"`
}

// TurnPermissionPayload forwards a live permission prompt from a Node to the Hub.
type TurnPermissionPayload struct {
	TurnID    string                `json:"turnId"`
	PermReqID string                `json:"permReqId"`
	Request   acp.PermissionRequest `json:"request"`
}

// PermissionReplyPayload sends the Hub's permission decision back to the Node.
type PermissionReplyPayload struct {
	TurnID    string                 `json:"turnId"`
	PermReqID string                 `json:"permReqId"`
	Response  acp.PermissionResponse `json:"response"`
}

// TurnDonePayload signals completion (or failure/cancellation) of a remote turn.
type TurnDonePayload struct {
	TurnID    string              `json:"turnId"`
	Result    executor.TurnResult `json:"result"`
	Error     string              `json:"error,omitempty"`
	Cancelled bool                `json:"cancelled,omitempty"`
}

func marshalEnvelope(msgType, turnID, requestID string, payload any) ([]byte, error) {
	env := Envelope{
		MsgType:   msgType,
		TurnID:    turnID,
		RequestID: requestID,
	}
	if payload != nil {
		raw, err := json.Marshal(payload)
		if err != nil {
			return nil, fmt.Errorf("marshal %s payload: %w", msgType, err)
		}
		env.Payload = raw
	}
	data, err := json.Marshal(env)
	if err != nil {
		return nil, fmt.Errorf("marshal %s envelope: %w", msgType, err)
	}
	return data, nil
}

func unmarshalPayload[T any](raw json.RawMessage) (T, error) {
	var out T
	if len(raw) == 0 {
		return out, nil
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return out, err
	}
	return out, nil
}
