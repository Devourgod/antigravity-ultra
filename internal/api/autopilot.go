package api

import (
	"net/http"
	"strings"

	"agu/internal/agent"
	"agu/internal/domain"
	"agu/internal/storage"
)

func (s *Server) visibleAutopilots(r *http.Request, projectID string) ([]domain.Autopilot, error) {
	list, err := s.store.ListAutopilots(r.Context(), projectID)
	if err != nil {
		return nil, err
	}
	p := s.principal(r)
	if p.IsAdmin {
		return list, nil
	}
	out := make([]domain.Autopilot, 0, len(list))
	for _, ap := range list {
		if s.projectRole(r.Context(), p, ap.ProjectID) != "" {
			out = append(out, ap)
		}
	}
	return out, nil
}

func (s *Server) handleListAutopilots(w http.ResponseWriter, r *http.Request) {
	projectID := strings.TrimSpace(r.URL.Query().Get("projectId"))
	if projectID != "" && projectID != domain.StudioProjectID {
		if !s.requireProjectRead(w, r, projectID) {
			return
		}
	}
	list, err := s.visibleAutopilots(r, projectID)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, 200, list)
}

func (s *Server) handleGetAutopilot(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	ap, err := s.store.GetAutopilot(r.Context(), id)
	if err != nil {
		writeErr(w, err)
		return
	}
	if !s.requireProjectRead(w, r, ap.ProjectID) {
		return
	}
	writeJSON(w, 200, ap)
}

func (s *Server) handleStartAutopilot(w http.ResponseWriter, r *http.Request) {
	projectID := r.PathValue("id")
	if !s.requireProjectWrite(w, r, projectID) {
		return
	}
	in, err := decode[struct {
		Title           string  `json:"title"`
		Goal            string  `json:"goal"`
		ReviewPrompt    string  `json:"reviewPrompt"`
		DurationMinutes int     `json:"durationMinutes"`
		DurationHours   float64 `json:"durationHours"`
		MaxRounds       int     `json:"maxRounds"`
		ReviewEvery     *int    `json:"reviewEvery"`
		Model           string  `json:"model"`
	}](r)
	if err != nil {
		writeJSON(w, 400, map[string]string{"error": "请求格式错误"})
		return
	}
	durMins := in.DurationMinutes
	if durMins <= 0 && in.DurationHours > 0 {
		durMins = int(in.DurationHours * 60)
	}
	if durMins <= 0 {
		durMins = 600 // default 10 hours
	}
	reviewEvery := 1
	if in.ReviewEvery != nil {
		reviewEvery = *in.ReviewEvery
	}
	if !agent.IsValidModelName(in.Model) {
		writeJSON(w, 400, map[string]string{"error": "模型标识包含非法字符"})
		return
	}
	ap, err := s.rt.StartAutopilot(r.Context(), storage.AutopilotInput{
		ProjectID:       projectID,
		Title:           in.Title,
		Goal:            in.Goal,
		ReviewPrompt:    in.ReviewPrompt,
		DurationMinutes: durMins,
		MaxRounds:       in.MaxRounds,
		ReviewEvery:     reviewEvery,
		Model:           in.Model,
	})
	if err != nil {
		writeJSON(w, 400, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, 201, ap)
}

func (s *Server) handleUpdateAutopilot(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	cur, err := s.store.GetAutopilot(r.Context(), id)
	if err != nil {
		writeErr(w, err)
		return
	}
	if !s.requireProjectWrite(w, r, cur.ProjectID) {
		return
	}
	in, err := decode[struct {
		Goal          string  `json:"goal"`
		ReviewPrompt  *string `json:"reviewPrompt"`
		ExtendMinutes int     `json:"extendMinutes"`
	}](r)
	if err != nil {
		writeJSON(w, 400, map[string]string{"error": "请求格式错误"})
		return
	}
	ap, err := s.rt.UpdateAutopilotGoal(r.Context(), id, in.Goal, in.ReviewPrompt, in.ExtendMinutes)
	if err != nil {
		writeJSON(w, 400, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, 200, ap)
}

func (s *Server) handlePauseAutopilot(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	cur, err := s.store.GetAutopilot(r.Context(), id)
	if err != nil {
		writeErr(w, err)
		return
	}
	if !s.requireProjectWrite(w, r, cur.ProjectID) {
		return
	}
	ap, err := s.rt.PauseAutopilot(r.Context(), id)
	if err != nil {
		writeJSON(w, 400, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, 200, ap)
}

func (s *Server) handleResumeAutopilot(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	cur, err := s.store.GetAutopilot(r.Context(), id)
	if err != nil {
		writeErr(w, err)
		return
	}
	if !s.requireProjectWrite(w, r, cur.ProjectID) {
		return
	}
	ap, err := s.rt.ResumeAutopilot(r.Context(), id)
	if err != nil {
		writeJSON(w, 400, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, 200, ap)
}

func (s *Server) handleStopAutopilot(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	cur, err := s.store.GetAutopilot(r.Context(), id)
	if err != nil {
		writeErr(w, err)
		return
	}
	if !s.requireProjectWrite(w, r, cur.ProjectID) {
		return
	}
	ap, err := s.rt.StopAutopilot(r.Context(), id)
	if err != nil {
		writeJSON(w, 400, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, 200, ap)
}
