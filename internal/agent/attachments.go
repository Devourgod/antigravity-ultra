package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"agu/internal/domain"
)

type resolvedAttachment struct {
	Attachment domain.Attachment
	Path       string
	Mime       string
	Size       int64
	IsImage    bool
}

func isInlineImageMime(m string) bool {
	base := strings.ToLower(strings.TrimSpace(strings.Split(m, ";")[0]))
	switch base {
	case "image/png", "image/jpeg", "image/webp", "image/gif":
		return true
	default:
		return false
	}
}

func formatByteSize(n int64) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KB", float64(n)/(1<<10))
	default:
		return fmt.Sprintf("%d B", n)
	}
}

// latestUserAttachments returns recent user file/image attachments resolved to local files.
// When onlyLatestUser is true (resumed ACP session), only the newest user message is
// inspected so prior turns' attachments are not re-sent on subsequent text-only turns.
// When onlyLatestUser is false (new/cold-replayed session), up to the last 2 user
// messages are checked so a recent reference file survives a cold restart.
func (r *Runtime) latestUserAttachments(ctx context.Context, threadID string, onlyLatestUser bool) []resolvedAttachment {
	t, err := r.store.GetThread(ctx, threadID)
	if err != nil {
		return nil
	}
	msgs, err := r.store.ListMessages(ctx, threadID, 100)
	if err != nil {
		return nil
	}
	uploadDir := r.Config().Server.UploadDir
	maxUserCheck := 2
	if onlyLatestUser {
		maxUserCheck = 1
	}
	userSeen := 0
	for i := len(msgs) - 1; i >= 0 && userSeen < maxUserCheck; i-- {
		m := msgs[i]
		if m.Role != "user" {
			continue
		}
		userSeen++
		if strings.TrimSpace(m.Attachments) == "" || m.Attachments == "[]" {
			continue
		}
		var atts []domain.Attachment
		if json.Unmarshal([]byte(m.Attachments), &atts) != nil || len(atts) == 0 {
			continue
		}
		var out []resolvedAttachment
		for _, a := range atts {
			u, err := r.store.GetUpload(ctx, a.ID)
			if err != nil || u.ProjectID != t.ProjectID {
				continue
			}
			abs := filepath.Join(uploadDir, filepath.FromSlash(u.Path))
			if full, err := filepath.Abs(abs); err == nil {
				abs = full
			}
			info, err := os.Stat(abs)
			if err != nil || info.IsDir() {
				continue
			}
			mime := strings.TrimSpace(u.Mime)
			if mime == "" {
				mime = "application/octet-stream"
			}
			out = append(out, resolvedAttachment{
				Attachment: a,
				Path:       abs,
				Mime:       mime,
				Size:       info.Size(),
				IsImage:    isInlineImageMime(mime),
			})
		}
		if len(out) > 0 {
			return out
		}
	}
	return nil
}
