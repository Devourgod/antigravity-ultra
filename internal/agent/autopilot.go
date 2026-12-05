package agent

import (
	"context"
	"fmt"
	"log"
	"strings"
	"time"

	"agu/internal/domain"
	"agu/internal/storage"
)

const autopilotCircuitBreakerLimit = 3

func isAutopilotThreadTitle(title string) bool {
	return strings.HasPrefix(strings.TrimSpace(title), "[值守")
}

func isAutopilotReviewTitle(title string) bool {
	s := strings.TrimSpace(title)
	return strings.HasPrefix(s, "[值守体验]") || strings.HasPrefix(s, "[值守审查")
}

func (r *Runtime) isThreadRunning(threadID string) bool {
	r.mu.Lock()
	busy := r.running[threadID]
	r.mu.Unlock()
	return busy
}

// WakeAutopilot nudges the persistent Autopilot scheduler loop immediately
// (e.g. right after a work/review turn finishes or an autopilot starts/resumes).
func (r *Runtime) WakeAutopilot() {
	if r.apWake == nil {
		return
	}
	select {
	case r.apWake <- struct{}{}:
	default:
	}
}

// StartAutopilot persists and activates a new multi-hour autonomous build → experience-review → optimize
// loop for a business project using persistent long-lived thread(s).
func (r *Runtime) StartAutopilot(ctx context.Context, in storage.AutopilotInput) (domain.Autopilot, error) {
	in.ProjectID = strings.TrimSpace(in.ProjectID)
	in.Title = strings.TrimSpace(in.Title)
	in.Goal = strings.TrimSpace(in.Goal)
	in.ReviewPrompt = strings.TrimSpace(in.ReviewPrompt)
	if in.ProjectID == "" {
		return domain.Autopilot{}, fmt.Errorf("必须指定目标项目（projectId）")
	}
	project, err := r.store.GetProject(ctx, in.ProjectID)
	if err != nil {
		return domain.Autopilot{}, err
	}
	if project.Kind == domain.ProjectKindStudio || project.ID == domain.StudioProjectID {
		return domain.Autopilot{}, fmt.Errorf("工作室总控本身不能直接作为值守目标，请指定具体的业务项目（projectId）")
	}
	if in.Goal == "" {
		return domain.Autopilot{}, fmt.Errorf("请提供通宵值守的总目标与验收方向（goal）")
	}
	if in.Title == "" {
		in.Title = clip(in.Goal, 28)
	}
	if in.DurationMinutes <= 0 {
		in.DurationMinutes = 600 // default 10 hours
	}
	if in.MaxRounds <= 0 {
		in.MaxRounds = 30
	}

	r.apMu.Lock()
	if existing, lerr := r.store.ListAutopilots(ctx, in.ProjectID); lerr == nil {
		for _, cur := range existing {
			if cur.Status == domain.AutopilotRunning || cur.Status == domain.AutopilotPaused {
				r.apMu.Unlock()
				return domain.Autopilot{}, fmt.Errorf("该项目已有进行中的通宵值守「%s」（%s），请先停止后再启动新任务", cur.Title, cur.ID)
			}
		}
	}
	ap, err := r.store.CreateAutopilot(ctx, in)
	r.apMu.Unlock()
	if err != nil {
		return domain.Autopilot{}, err
	}
	r.broadcastAutopilot(ctx, ap)

	reviewDesc := "每轮结束后由独立体验官试玩并回传直观感受"
	if ap.ReviewEvery <= 0 {
		reviewDesc = "单会话持续研发推进（不插体验官）"
	} else if ap.ReviewEvery > 1 {
		reviewDesc = fmt.Sprintf("每 %d 轮由独立体验官试玩反馈", ap.ReviewEvery)
	}
	r.postCoordinatorNote(ctx, ap.ProjectID, fmt.Sprintf(
		"🌙 **已启动通宵值守「%s」**\n- 目标时长：%s（预计截止 `%s`）\n- 模式：持续保留研发会话（不重置不隐藏）· 最多 %d 轮 · %s\n- 总目标：%s",
		ap.Title,
		formatDurationCN(time.Duration(ap.DurationMinutes)*time.Minute),
		ap.DeadlineAt.Local().Format("01-02 15:04"),
		ap.MaxRounds,
		reviewDesc,
		clip(ap.Goal, 400),
	))

	r.WakeAutopilot()
	return ap, nil
}

// PauseAutopilot pauses an active autopilot so the current in-flight turn can wrap up
// gracefully without kicking off the next round until resumed.
func (r *Runtime) PauseAutopilot(ctx context.Context, id string) (domain.Autopilot, error) {
	r.apMu.Lock()
	defer r.apMu.Unlock()

	ap, err := r.store.GetAutopilot(ctx, id)
	if err != nil {
		return domain.Autopilot{}, err
	}
	if ap.Status != domain.AutopilotRunning {
		return ap, nil
	}
	ap.Status = domain.AutopilotPaused
	if err := r.store.SaveAutopilot(ctx, ap); err != nil {
		return domain.Autopilot{}, err
	}
	ap, _ = r.store.GetAutopilot(ctx, id)
	r.broadcastAutopilot(ctx, ap)
	return ap, nil
}

// ResumeAutopilot resumes a paused autopilot (extending deadline by 60m if already expired)
// and wakes the scheduler immediately.
func (r *Runtime) ResumeAutopilot(ctx context.Context, id string) (domain.Autopilot, error) {
	r.apMu.Lock()
	ap, err := r.store.GetAutopilot(ctx, id)
	if err != nil {
		r.apMu.Unlock()
		return domain.Autopilot{}, err
	}
	if ap.Status != domain.AutopilotPaused {
		r.apMu.Unlock()
		return ap, fmt.Errorf("仅已暂停的值守任务可以继续（当前状态：%s）", ap.Status)
	}
	ap.Status = domain.AutopilotRunning
	ap.ConsecutiveErrors = 0
	if !time.Now().UTC().Before(ap.DeadlineAt) {
		ap.DeadlineAt = time.Now().UTC().Add(60 * time.Minute)
		ap.DurationMinutes += 60
	}
	if ap.CurrentRound >= ap.MaxRounds {
		ap.MaxRounds = ap.CurrentRound + 5
	}
	if err := r.store.SaveAutopilot(ctx, ap); err != nil {
		r.apMu.Unlock()
		return domain.Autopilot{}, err
	}
	ap, _ = r.store.GetAutopilot(ctx, id)
	r.apMu.Unlock()

	r.broadcastAutopilot(ctx, ap)
	r.WakeAutopilot()
	return ap, nil
}

// StopAutopilot stops a running or paused autopilot and cancels any active session turn.
func (r *Runtime) StopAutopilot(ctx context.Context, id string) (domain.Autopilot, error) {
	r.apMu.Lock()
	ap, err := r.store.GetAutopilot(ctx, id)
	if err != nil {
		r.apMu.Unlock()
		return domain.Autopilot{}, err
	}
	if ap.Status == domain.AutopilotCompleted || ap.Status == domain.AutopilotStopped || ap.Status == domain.AutopilotFailed {
		r.apMu.Unlock()
		return ap, nil
	}
	activeThread := ap.ActiveThreadID
	now := time.Now().UTC()
	ap.Status = domain.AutopilotStopped
	ap.ActiveThreadID = ""
	ap.FinishedAt = &now
	if err := r.store.SaveAutopilot(ctx, ap); err != nil {
		r.apMu.Unlock()
		return domain.Autopilot{}, err
	}
	ap, _ = r.store.GetAutopilot(ctx, id)
	r.apMu.Unlock()

	if activeThread != "" {
		if th, err := r.store.GetThread(ctx, activeThread); err == nil && domain.Active(th.Status) {
			_ = r.CancelThread(ctx, activeThread)
		}
	}
	r.broadcastAutopilot(ctx, ap)
	r.postCoordinatorNote(ctx, ap.ProjectID, fmt.Sprintf(
		"⏹️ **通宵值守「%s」已手动停止**（已完成至第 %d 轮，研发与体验会话已保留在项目列表中）。",
		ap.Title, ap.CurrentRound,
	))
	return ap, nil
}

// UpdateAutopilotGoal lets the user steer the goal, review perspective, or extend remaining time mid-run.
func (r *Runtime) UpdateAutopilotGoal(ctx context.Context, id, goal string, reviewPrompt *string, extendMinutes int) (domain.Autopilot, error) {
	r.apMu.Lock()
	defer r.apMu.Unlock()

	ap, err := r.store.GetAutopilot(ctx, id)
	if err != nil {
		return domain.Autopilot{}, err
	}
	if g := strings.TrimSpace(goal); g != "" {
		ap.Goal = g
	}
	if reviewPrompt != nil {
		ap.ReviewPrompt = strings.TrimSpace(*reviewPrompt)
	}
	if extendMinutes != 0 {
		ap.DeadlineAt = ap.DeadlineAt.Add(time.Duration(extendMinutes) * time.Minute)
		ap.DurationMinutes += extendMinutes
		if ap.DurationMinutes < 10 {
			ap.DurationMinutes = 10
		}
	}
	if err := r.store.SaveAutopilot(ctx, ap); err != nil {
		return domain.Autopilot{}, err
	}
	ap, _ = r.store.GetAutopilot(ctx, id)
	r.broadcastAutopilot(ctx, ap)
	return ap, nil
}

func (r *Runtime) autopilotLoop() {
	defer r.wg.Done()
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()

	for {
		r.tickAllAutopilots(r.ctx)
		select {
		case <-r.ctx.Done():
			return
		case <-r.apWake:
		case <-ticker.C:
		}
	}
}

func (r *Runtime) tickAllAutopilots(ctx context.Context) {
	if ctx.Err() != nil {
		return
	}
	r.apMu.Lock()
	defer r.apMu.Unlock()

	list, err := r.store.ListRunningAutopilots(ctx)
	if err != nil {
		log.Printf("autopilot list: %v", err)
		return
	}
	for _, ap := range list {
		if ctx.Err() != nil {
			return
		}
		if err := r.tickAutopilotLocked(ctx, ap); err != nil {
			log.Printf("autopilot %s (%s): %v", ap.ID, ap.Title, err)
		}
	}
}

func (r *Runtime) tickAutopilotLocked(ctx context.Context, ap domain.Autopilot) error {
	project, err := r.store.GetProject(ctx, ap.ProjectID)
	if err != nil {
		if err == storage.ErrNotFound {
			now := time.Now().UTC()
			ap.Status = domain.AutopilotStopped
			ap.FinishedAt = &now
			_ = r.store.SaveAutopilot(ctx, ap)
		}
		return err
	}

	now := time.Now().UTC()

	// Case 1: No active thread yet -> kick off Round 1 in the persistent build session.
	if strings.TrimSpace(ap.ActiveThreadID) == "" {
		if !now.Before(ap.DeadlineAt) || ap.CurrentRound >= ap.MaxRounds {
			return r.finishAutopilotLocked(ctx, project, ap, "已到达预定值守时长/轮次上限，通宵值守圆满结束。")
		}
		return r.advanceBuildRoundLocked(ctx, project, ap, "")
	}

	// Guard against the tiny window between CompleteThread() and delete(r.running, tid)
	// so follow-up SubmitUserMessage always sees busy==false and enqueues cleanly.
	if r.isThreadRunning(ap.ActiveThreadID) {
		return nil
	}

	// Case 2: Inspect the currently active session thread.
	oldActiveID := ap.ActiveThreadID
	th, err := r.store.GetThread(ctx, oldActiveID)
	if err != nil {
		if err == storage.ErrNotFound {
			ap.ActiveThreadID = ""
			if ap.BuildThreadID == oldActiveID {
				ap.BuildThreadID = ""
			}
			if ap.ReviewThreadID == oldActiveID {
				ap.ReviewThreadID = ""
			}
			return r.store.SaveAutopilot(ctx, ap)
		}
		return err
	}

	switch th.Status {
	case domain.StatusQueued, domain.StatusRunning, domain.StatusWaitingPermission:
		return nil

	case domain.StatusWaitingDecision:
		// Never stall overnight on an interactive decision card: auto-nudge with autonomous directive.
		if time.Since(th.UpdatedAt) >= 5*time.Second {
			nudgeMarker := "【通宵值守自动推进】"
			alreadyNudged := false
			if msgs, err := r.store.ListMessages(ctx, th.ID, 2); err == nil && len(msgs) > 0 {
				if strings.Contains(msgs[len(msgs)-1].Body, nudgeMarker) {
					alreadyNudged = true
				}
			}
			if !alreadyNudged {
				_, _ = r.SubmitUserMessage(ctx, th.ProjectID, th.ID,
					nudgeMarker+" 当前处于无人值守模式，请直接按你推荐的最稳妥方案自主拍板并继续推进，不要等待人工回复。",
					"user", "", "[]")
			}
		}
		return nil

	case domain.StatusFailed, domain.StatusCancelled, domain.StatusBlocked:
		ap.ConsecutiveErrors++
		latest := r.latestThreadSummary(ctx, th.ID)
		if latest != "" {
			ap.LastSummary = clip(latest, 1000)
		}

		if ap.ConsecutiveErrors >= autopilotCircuitBreakerLimit {
			ap.Status = domain.AutopilotPaused
			ap.ActiveThreadID = ""
			ap.LastSummary = fmt.Sprintf("连续 %d 轮出现失败/中断（最近状态：%s），已触发熔断自动暂停。", ap.ConsecutiveErrors, th.Status)
			if err := r.store.SaveAutopilot(ctx, ap); err != nil {
				return err
			}
			ap, _ = r.store.GetAutopilot(ctx, ap.ID)
			r.broadcastAutopilot(ctx, ap)

			alert := fmt.Sprintf(
				"⚠️ **通宵值守「%s」已触发熔断自动暂停**\n- 原因：连续 %d 轮执行失败或被中断（最后状态：`%s`）\n- 最近摘要：%s\n- 研发与体验会话已保留在列表中，检查原因后可在右侧「通宵值守」卡片点 **继续** 恢复。",
				ap.Title, ap.ConsecutiveErrors, th.Status, clip(latest, 400),
			)
			r.postCoordinatorNote(ctx, project.ID, alert)
			r.postStudioNote(ctx, fmt.Sprintf("⚠️ 项目「%s」的通宵值守「%s」连续 %d 轮异常，已熔断暂停。", project.Name, ap.Title, ap.ConsecutiveErrors))
			return nil
		}

		if !now.Before(ap.DeadlineAt) || ap.CurrentRound >= ap.MaxRounds {
			return r.finishAutopilotLocked(ctx, project, ap, "已到达预定值守截止时间，结束本轮值守。")
		}
		recoveryHint := fmt.Sprintf("上一轮执行意外中断（状态：%s），请先确认当前工作区与试玩包状态，直接承接进度继续推进下一阶段打磨。", th.Status)
		return r.advanceBuildRoundLocked(ctx, project, ap, recoveryHint)

	case domain.StatusCompleted, domain.StatusWaitingMerge:
		ap.ConsecutiveErrors = 0
		latestReport := r.latestAssistantBody(ctx, th.ID)
		if latestReport != "" {
			ap.LastSummary = clip(latestReport, 1200)
		}

		if ap.Phase == domain.AutopilotPhaseBuild {
			if !now.Before(ap.DeadlineAt) || ap.CurrentRound >= ap.MaxRounds {
				return r.finishAutopilotLocked(ctx, project, ap, "已到达预定值守时长/轮次上限，通宵值守圆满结束。")
			}
			if ap.ReviewEvery > 0 && ap.CurrentRound%ap.ReviewEvery == 0 {
				return r.advanceReviewRoundLocked(ctx, project, ap, latestReport)
			}
			return r.advanceBuildRoundLocked(ctx, project, ap, "")
		}

		// Phase == review completed! Deliver concise experience feedback straight back into the persistent build session.
		if latestReport != "" {
			ap.LastReviewNotes = clip(latestReport, 2600)
		}
		if !now.Before(ap.DeadlineAt) || ap.CurrentRound >= ap.MaxRounds {
			return r.finishAutopilotLocked(ctx, project, ap, "已完成最后一轮体验反馈并到达预定值守截止时间，通宵值守圆满结束。")
		}
		return r.advanceBuildRoundLocked(ctx, project, ap, latestReport)
	}

	return nil
}

// advanceBuildRoundLocked keeps ONE persistent developer session alive across all rounds
// (reusing ap.BuildThreadID via SubmitUserMessage so context & observability stay continuous).
func (r *Runtime) advanceBuildRoundLocked(ctx context.Context, project domain.Project, ap domain.Autopilot, feedback string) error {
	ap.CurrentRound++
	ap.Phase = domain.AutopilotPhaseBuild

	// Reuse existing persistent build thread whenever available
	if tid := strings.TrimSpace(ap.BuildThreadID); tid != "" {
		if existing, err := r.store.GetThread(ctx, tid); err == nil && existing.ProjectID == project.ID {
			if existing.Resolution == domain.ResolutionResolved {
				_ = r.ReopenThread(ctx, existing.ID)
			}
			followup := r.buildAutopilotBuildFollowupPrompt(ap, feedback)
			if _, err := r.SubmitUserMessage(ctx, project.ID, existing.ID, followup, "user", "", "[]"); err != nil {
				return err
			}
			ap.ActiveThreadID = existing.ID
			if err := r.store.SaveAutopilot(ctx, ap); err != nil {
				return err
			}
			ap, _ = r.store.GetAutopilot(ctx, ap.ID)
			r.broadcastAutopilot(ctx, ap)
			return nil
		}
		// Thread was manually deleted -> fall through to create a replacement
		ap.BuildThreadID = ""
	}

	title := fmt.Sprintf("[值守研发] %s", clip(ap.Title, 24))
	brief := r.buildAutopilotBuildFirstPrompt(project, ap, feedback)
	th, err := r.CreateSession(ctx, project.ID, "", title, brief, domain.ModeWork, false, "[]", ap.Model)
	if err != nil {
		return err
	}
	ap.BuildThreadID = th.ID
	ap.ActiveThreadID = th.ID
	if err := r.store.SaveAutopilot(ctx, ap); err != nil {
		return err
	}
	ap, _ = r.store.GetAutopilot(ctx, ap.ID)
	r.broadcastAutopilot(ctx, ap)
	return nil
}

// advanceReviewRoundLocked keeps ONE persistent independent read-only experience reviewer thread
// so it stays decoupled from code authoring, remembers prior impressions, and stays inspectable.
func (r *Runtime) advanceReviewRoundLocked(ctx context.Context, project domain.Project, ap domain.Autopilot, buildReport string) error {
	ap.Phase = domain.AutopilotPhaseReview

	if tid := strings.TrimSpace(ap.ReviewThreadID); tid != "" {
		if existing, err := r.store.GetThread(ctx, tid); err == nil && existing.ProjectID == project.ID {
			if existing.Resolution == domain.ResolutionResolved {
				_ = r.ReopenThread(ctx, existing.ID)
			}
			followup := r.buildAutopilotReviewFollowupPrompt(ap, buildReport)
			if _, err := r.SubmitUserMessage(ctx, project.ID, existing.ID, followup, "user", "", "[]"); err != nil {
				return err
			}
			ap.ActiveThreadID = existing.ID
			if err := r.store.SaveAutopilot(ctx, ap); err != nil {
				return err
			}
			ap, _ = r.store.GetAutopilot(ctx, ap.ID)
			r.broadcastAutopilot(ctx, ap)
			return nil
		}
		ap.ReviewThreadID = ""
	}

	title := fmt.Sprintf("[值守体验] %s", clip(ap.Title, 24))
	brief := r.buildAutopilotReviewFirstPrompt(project, ap, buildReport)
	th, err := r.CreateSession(ctx, project.ID, "", title, brief, domain.ModeReadOnly, false, "[]", ap.Model)
	if err != nil {
		return err
	}
	ap.ReviewThreadID = th.ID
	ap.ActiveThreadID = th.ID
	if err := r.store.SaveAutopilot(ctx, ap); err != nil {
		return err
	}
	ap, _ = r.store.GetAutopilot(ctx, ap.ID)
	r.broadcastAutopilot(ctx, ap)
	return nil
}

func (r *Runtime) finishAutopilotLocked(ctx context.Context, project domain.Project, ap domain.Autopilot, reason string) error {
	now := time.Now().UTC()
	ap.Status = domain.AutopilotCompleted
	ap.ActiveThreadID = ""
	ap.FinishedAt = &now
	if err := r.store.SaveAutopilot(ctx, ap); err != nil {
		return err
	}
	ap, _ = r.store.GetAutopilot(ctx, ap.ID)
	r.broadcastAutopilot(ctx, ap)

	elapsed := now.Sub(ap.CreatedAt)
	if elapsed < 0 {
		elapsed = 0
	}
	var report strings.Builder
	fmt.Fprintf(&report, "🏁 **通宵值守战报 · %s**\n\n", ap.Title)
	fmt.Fprintf(&report, "- **结束原因**：%s\n", reason)
	fmt.Fprintf(&report, "- **累计推进**：共迭代 **%d 轮**，历时 **%s**（研发与体验官会话均完整保留在右侧讨论串中，随时可点开回看全过程）\n", ap.CurrentRound, formatDurationCN(elapsed))
	fmt.Fprintf(&report, "- **原始总目标**：%s\n", clip(ap.Goal, 500))
	if strings.TrimSpace(ap.LastSummary) != "" {
		fmt.Fprintf(&report, "\n### 最后一轮交付摘要\n%s\n", clip(ap.LastSummary, 1000))
	}
	if strings.TrimSpace(ap.LastReviewNotes) != "" {
		fmt.Fprintf(&report, "\n### 最近一次体验官感受\n%s\n", clip(ap.LastReviewNotes, 1000))
	}
	r.postCoordinatorNote(ctx, project.ID, report.String())
	r.postStudioNote(ctx, fmt.Sprintf(
		"🏁 **项目「%s」通宵值守「%s」已完成**（共 %d 轮 · 历时 %s）。\n> 最新结论：%s",
		project.Name, ap.Title, ap.CurrentRound, formatDurationCN(elapsed), clip(ap.LastSummary, 300),
	))
	return nil
}

func (r *Runtime) buildAutopilotBuildFirstPrompt(project domain.Project, ap domain.Autopilot, extraNote string) string {
	remaining := time.Until(ap.DeadlineAt)
	if remaining < 0 {
		remaining = 0
	}
	rules := resolvePrompt(r.Config().Prompts.AutopilotBuild, DefaultAutopilotBuildRules)

	var b strings.Builder
	fmt.Fprintf(&b, "【AGU 通宵值守 · 持续研发主会话（第 %d / %d 轮）】\n", ap.CurrentRound, ap.MaxRounds)
	fmt.Fprintf(&b, "项目：%s | 剩余值守时长：约 %s（预计截止 %s）\n\n",
		project.Name, formatDurationCN(remaining), ap.DeadlineAt.Local().Format("01-02 15:04"))
	fmt.Fprintf(&b, "### 总目标与核心标准\n%s\n\n", ap.Goal)
	if strings.TrimSpace(extraNote) != "" {
		fmt.Fprintf(&b, "### 当前衔接说明\n%s\n\n", extraNote)
	}
	fmt.Fprintf(&b, "### 值守研发原则\n%s\n", rules)
	return b.String()
}

func (r *Runtime) buildAutopilotBuildFollowupPrompt(ap domain.Autopilot, feedback string) string {
	remaining := time.Until(ap.DeadlineAt)
	if remaining < 0 {
		remaining = 0
	}
	var b strings.Builder
	fmt.Fprintf(&b, "【通宵值守 · 第 %d / %d 轮接力 | 剩余约 %s】\n\n", ap.CurrentRound, ap.MaxRounds, formatDurationCN(remaining))
	if strings.TrimSpace(feedback) != "" {
		fmt.Fprintf(&b, "刚刚「独立体验官」试玩了你的上一版，发来如下真实体验反馈：\n\n> %s\n\n",
			strings.ReplaceAll(strings.TrimSpace(feedback), "\n", "\n> "))
		b.WriteString("请认真消化上面这些玩家视角的直观感受，并回头对照最初定好的核心目标与制作标准，**自己发散思考**这一轮最能显著拔高画面质感、手感或乐趣的改法并落地（若体验官指出核心制作标准未落实或有粗糙敷衍，优先正面改透）。完成后简明交代这一版的变化与试玩入口即可。")
	} else {
		fmt.Fprintf(&b, "距离本次值守结束还有约 %s。请跳出来对照最初设定的总目标与核心标准：\n%s\n\n自主挑选下一项最能带来肉眼可见体验跃升的方向继续深入打磨，完成后简明交代本轮变化与试玩入口。",
			formatDurationCN(remaining), clip(ap.Goal, 900))
	}
	return b.String()
}

func (r *Runtime) buildAutopilotReviewFirstPrompt(project domain.Project, ap domain.Autopilot, buildReport string) string {
	remaining := time.Until(ap.DeadlineAt)
	if remaining < 0 {
		remaining = 0
	}
	baseRules := resolvePrompt(r.Config().Prompts.AutopilotReview, DefaultAutopilotReviewRules)

	var b strings.Builder
	fmt.Fprintf(&b, "【AGU 通宵值守 · 独立体验官会话（第 %d 轮 · 严格只读，不修改源码）】\n", ap.CurrentRound)
	fmt.Fprintf(&b, "项目：%s | 剩余值守时长：约 %s\n\n", project.Name, formatDurationCN(remaining))
	fmt.Fprintf(&b, "### 用户最初定下的总目标与核心标准\n%s\n\n", ap.Goal)
	if strings.TrimSpace(ap.ReviewPrompt) != "" {
		fmt.Fprintf(&b, "### 本次任务专属体验关注点（最高优先级）\n%s\n\n", ap.ReviewPrompt)
	}
	fmt.Fprintf(&b, "### 体验审查视角\n%s\n\n", baseRules)
	if strings.TrimSpace(buildReport) != "" {
		fmt.Fprintf(&b, "### 研发会话刚交付的第 %d 轮说明\n%s\n\n", ap.CurrentRound, clip(buildReport, 1600))
	}
	b.WriteString("请亲自查看最新实机画面/试玩体验，然后直接输出你要转达给研发会话的精炼体验感受（你的整段回复会直接转给研发，请务必像真人制作人/玩家一样短小精悍、直击感受，不要堆工程术语和代码行号）。")
	return b.String()
}

func (r *Runtime) buildAutopilotReviewFollowupPrompt(ap domain.Autopilot, buildReport string) string {
	remaining := time.Until(ap.DeadlineAt)
	if remaining < 0 {
		remaining = 0
	}
	var b strings.Builder
	fmt.Fprintf(&b, "【第 %d 轮新版本已就绪 · 剩余值守约 %s】\n\n", ap.CurrentRound, formatDurationCN(remaining))
	if strings.TrimSpace(ap.ReviewPrompt) != "" {
		fmt.Fprintf(&b, "当前专属体验关注点：%s\n\n", ap.ReviewPrompt)
	}
	if strings.TrimSpace(buildReport) != "" {
		fmt.Fprintf(&b, "研发刚汇报这一轮的改动：\n%s\n\n", clip(buildReport, 1600))
	}
	b.WriteString("请重新看一眼最新实机画面/上手试玩一圈，对照你上一轮吐槽过的点和用户最初定下的标准，用 4~8 句大白话直接反馈给研发：这版哪里确实变好了、哪里看着/玩着还是出戏或不爽、以及下一轮最值得放开思路去突破的方向（不要写长篇代码审计）。")
	return b.String()
}

func (r *Runtime) latestAssistantBody(ctx context.Context, threadID string) string {
	msgs, err := r.store.ListMessages(ctx, threadID, 12)
	if err != nil {
		return ""
	}
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role == "assistant" && strings.TrimSpace(msgs[i].Body) != "" {
			return strings.TrimSpace(msgs[i].Body)
		}
	}
	return ""
}

func (r *Runtime) latestThreadSummary(ctx context.Context, threadID string) string {
	msgs, err := r.store.ListMessages(ctx, threadID, 8)
	if err != nil {
		return ""
	}
	for i := len(msgs) - 1; i >= 0; i-- {
		if (msgs[i].Role == "assistant" || msgs[i].Role == "system") && strings.TrimSpace(msgs[i].Body) != "" {
			return strings.TrimSpace(msgs[i].Body)
		}
	}
	return ""
}

func (r *Runtime) broadcastAutopilot(ctx context.Context, ap domain.Autopilot) {
	r.emit(ctx, ap.ProjectID, ap.ActiveThreadID, "", "autopilot.updated", ap)
	if ap.ProjectID != domain.StudioProjectID {
		r.publishEphemeral(domain.StudioProjectID, "", "", "autopilot.updated", ap)
	}
}

func (r *Runtime) postCoordinatorNote(ctx context.Context, projectID, body string) {
	coord, err := r.store.CoordinatorThread(ctx, projectID)
	if err != nil {
		return
	}
	msg, err := r.store.AddMessage(ctx, storage.MessageInput{
		ProjectID: projectID,
		ThreadID:  coord.ID,
		Role:      "assistant",
		Kind:      "report",
		Body:      body,
	})
	if err == nil {
		r.publishMessage(ctx, msg)
	}
}

func (r *Runtime) postStudioNote(ctx context.Context, body string) {
	if _, err := r.store.GetProject(ctx, domain.StudioProjectID); err != nil {
		return
	}
	r.postCoordinatorNote(ctx, domain.StudioProjectID, body)
}

func formatDurationCN(d time.Duration) string {
	if d < time.Minute {
		secs := int(d.Seconds())
		if secs < 1 {
			return "不到 1 分钟"
		}
		return fmt.Sprintf("%d 秒", secs)
	}
	totalMins := int(d.Minutes())
	hours := totalMins / 60
	mins := totalMins % 60
	if hours == 0 {
		return fmt.Sprintf("%d 分钟", mins)
	}
	if mins == 0 {
		return fmt.Sprintf("%d 小时", hours)
	}
	return fmt.Sprintf("%d 小时 %d 分钟", hours, mins)
}
