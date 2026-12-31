package app

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"sort"
	"strings"
	"time"

	"cloudstrm/internal/quark"
	"cloudstrm/internal/store"
	"cloudstrm/internal/syncer"
)

var errInvalidInput = errors.New("输入有误")

type taskInput struct {
	Name              string   `json:"name"`
	SiteURL           string   `json:"site_url"`
	URLPrefix         *string  `json:"url_prefix"`
	MountPath         string   `json:"mount_path"`
	RootFID           string   `json:"root_fid"`
	OutputDir         string   `json:"output_dir"`
	Schedule          string   `json:"schedule"`
	Enabled           *bool    `json:"enabled"`
	VideoExtensions   []string `json:"video_extensions"`
	SidecarExtensions []string `json:"sidecar_extensions"`
	MinFileSizeMB     int64    `json:"min_file_size_mb"`
}

func (in taskInput) newTask() store.Task {
	t := store.Task{
		Name:              in.Name,
		SiteURL:           in.SiteURL,
		MountPath:         in.MountPath,
		RootFID:           in.RootFID,
		OutputDir:         in.OutputDir,
		Schedule:          in.Schedule,
		Enabled:           true,
		VideoExtensions:   append([]string(nil), in.VideoExtensions...),
		SidecarExtensions: cloneStringsOrNil(in.SidecarExtensions),
		MinFileSizeMB:     in.MinFileSizeMB,
	}
	if in.URLPrefix != nil {
		t.URLPrefix = *in.URLPrefix
	} else {
		t.URLPrefix = store.DefaultURLPrefix
	}
	if in.Enabled != nil {
		t.Enabled = *in.Enabled
	}
	t.ApplyDefaults()
	return t
}

func cloneStringsOrNil(in []string) []string {
	if in == nil {
		return nil
	}
	return append([]string{}, in...)
}

func (in taskInput) updateTask(base store.Task) store.Task {
	t := base
	t.Name = in.Name
	t.SiteURL = in.SiteURL
	if in.URLPrefix != nil {
		t.URLPrefix = *in.URLPrefix
	}
	t.MountPath = in.MountPath
	t.RootFID = in.RootFID
	t.OutputDir = in.OutputDir
	t.Schedule = in.Schedule
	if in.Enabled != nil {
		t.Enabled = *in.Enabled
	}
	if in.VideoExtensions != nil {
		t.VideoExtensions = append([]string(nil), in.VideoExtensions...)
	}
	if in.SidecarExtensions != nil {
		t.SidecarExtensions = append([]string{}, in.SidecarExtensions...)
	}
	t.MinFileSizeMB = in.MinFileSizeMB
	return t
}

type taskView struct {
	store.Task
	Running      bool        `json:"running"`
	RunningRunID string      `json:"running_run_id,omitempty"`
	NextRun      *time.Time  `json:"next_run,omitempty"`
	LastRun      *syncer.Run `json:"last_run,omitempty"`
}

func (s *Server) taskView(t store.Task) taskView {
	v := taskView{Task: t}
	v.Running, v.RunningRunID = s.manager.Runtime(t.ID)
	if nr := s.scheduler.NextRun(t.ID); !nr.IsZero() {
		tm := nr
		v.NextRun = &tm
	}
	runs := s.manager.TaskRuns(t.ID, false)
	if len(runs) > 0 {
		last := runs[0]
		v.LastRun = &last
	}
	return v
}

func (s *Server) handleOverview(w http.ResponseWriter, r *http.Request) {
	tasks := s.store.ListTasks()
	type stats struct {
		Tasks        int  `json:"tasks"`
		EnabledTasks int  `json:"enabled_tasks"`
		RunningTasks int  `json:"running_tasks"`
		Connected    bool `json:"-"`
	}
	st := stats{Tasks: len(tasks)}
	var nextAt *time.Time
	for _, t := range tasks {
		if t.Enabled {
			st.EnabledTasks++
			if nr := s.scheduler.NextRun(t.ID); !nr.IsZero() {
				if nextAt == nil || nr.Before(*nextAt) {
					v := nr
					nextAt = &v
				}
			}
		}
		running, _ := s.manager.Runtime(t.ID)
		if running {
			st.RunningTasks++
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"version":     s.version,
		"quark":       s.quark.Status(),
		"stats":       st,
		"next_run":    nextAt,
		"recent_runs": s.manager.RecentRuns(20),
	})
}

func (s *Server) handleListTasks(w http.ResponseWriter, r *http.Request) {
	tasks := s.store.ListTasks()
	out := make([]taskView, 0, len(tasks))
	for _, t := range tasks {
		out = append(out, s.taskView(t))
	}
	writeJSON(w, http.StatusOK, map[string]any{"tasks": out})
}

func (s *Server) handleGetTask(w http.ResponseWriter, r *http.Request) {
	t, ok := s.store.GetTask(r.PathValue("id"))
	if !ok {
		writeError(w, http.StatusNotFound, store.ErrNotFound.Error())
		return
	}
	writeJSON(w, http.StatusOK, s.taskView(t))
}

func (s *Server) handleCreateTask(w http.ResponseWriter, r *http.Request) {
	var in taskInput
	if err := decodeJSON(w, r, &in); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	s.configMu.Lock()
	defer s.configMu.Unlock()
	t := in.newTask()
	if err := store.ValidateAndNormalize(&t, s.store.ListTasks(), "", s.dataDir); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	created, err := s.store.CreateTask(t)
	if err != nil {
		s.serverError(w, "保存任务失败", err)
		return
	}
	s.scheduler.Reload()
	writeJSON(w, http.StatusCreated, s.taskView(created))
}

func (s *Server) handleUpdateTask(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var in taskInput
	if err := decodeJSON(w, r, &in); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	s.configMu.Lock()
	defer s.configMu.Unlock()
	var updated store.Task
	err := s.manager.WithIdle(id, func() error {
		base, ok := s.store.GetTask(id)
		if !ok {
			return store.ErrNotFound
		}
		t := in.updateTask(base)
		if err := store.ValidateAndNormalize(&t, s.store.ListTasks(), id, s.dataDir); err != nil {
			return fmt.Errorf("%w: %v", errInvalidInput, err)
		}
		result, err := s.store.UpdateTask(id, t)
		if err != nil {
			return err
		}
		updated = result
		s.scheduler.Reload()
		return nil
	})
	if err != nil {
		s.taskMutationError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, s.taskView(updated))
}

func (s *Server) handleDeleteTask(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	s.configMu.Lock()
	err := s.manager.WithIdle(id, func() error {
		if _, err := s.store.DeleteTask(id); err != nil {
			return err
		}
		s.scheduler.Reload()
		return nil
	})
	s.configMu.Unlock()
	if err != nil {
		s.taskMutationError(w, err)
		return
	}
	if err := s.manager.ForgetTask(id); err != nil {
		// Configuration is already gone; stale bookkeeping is cleaned later only
		// if the path becomes removable. Never touch the output directory here.
		log.Printf("任务 %s 已删除，但清理其运行记录失败: %v", id, err)
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) taskMutationError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, store.ErrNotFound):
		writeError(w, http.StatusNotFound, err.Error())
	case errors.Is(err, syncer.ErrTaskBusy):
		writeError(w, http.StatusConflict, err.Error())
	case errors.Is(err, errInvalidInput):
		msg := strings.TrimPrefix(err.Error(), errInvalidInput.Error()+": ")
		writeError(w, http.StatusBadRequest, msg)
	default:
		s.serverError(w, "保存任务配置失败", err)
	}
}

func (s *Server) handleRunTask(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	acct := s.quark.Status()
	if !acct.Connected {
		writeError(w, http.StatusConflict, quark.ErrNotLoggedIn.Error())
		return
	}
	if acct.ReauthNeeded {
		writeError(w, http.StatusConflict, quark.ErrReauthNeeded.Error())
		return
	}
	run, err := s.manager.Trigger(id, "manual")
	if err != nil {
		switch {
		case errors.Is(err, store.ErrNotFound):
			writeError(w, http.StatusNotFound, "任务不存在")
		case errors.Is(err, syncer.ErrAlreadyRunning):
			writeError(w, http.StatusConflict, err.Error())
		case errors.Is(err, syncer.ErrShuttingDown):
			writeError(w, http.StatusServiceUnavailable, err.Error())
		default:
			s.serverError(w, "启动任务失败", err)
		}
		return
	}
	writeJSON(w, http.StatusAccepted, run)
}

func (s *Server) handleCancelTask(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if _, ok := s.store.GetTask(id); !ok {
		writeError(w, http.StatusNotFound, "任务不存在")
		return
	}
	if err := s.manager.Cancel(id); err != nil {
		if errors.Is(err, syncer.ErrNotRunning) {
			writeError(w, http.StatusConflict, err.Error())
			return
		}
		s.serverError(w, "取消任务失败", err)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]bool{"ok": true})
}

func (s *Server) handleTaskRuns(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if _, ok := s.store.GetTask(id); !ok {
		writeError(w, http.StatusNotFound, "任务不存在")
		return
	}
	runs := s.manager.TaskRuns(id, false)
	writeJSON(w, http.StatusOK, map[string]any{"runs": runs})
}

func (s *Server) handleGetRun(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if _, ok := s.store.GetTask(id); !ok {
		writeError(w, http.StatusNotFound, "任务不存在")
		return
	}
	run, ok := s.manager.GetRun(id, r.PathValue("runID"))
	if !ok {
		writeError(w, http.StatusNotFound, "运行记录不存在")
		return
	}
	writeJSON(w, http.StatusOK, run)
}

func (s *Server) handleQuarkStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.quark.Status())
}

func (s *Server) handleQuarkQR(w http.ResponseWriter, r *http.Request) {
	qr, err := s.quark.StartQR(r.Context())
	if err != nil {
		s.quarkFailure(w, "生成夸克登录二维码失败", err)
		return
	}
	writeJSON(w, http.StatusOK, qr)
}

func (s *Server) handleQuarkPoll(w http.ResponseWriter, r *http.Request) {
	res, err := s.quark.PollQR(r.Context(), r.PathValue("session"))
	if err != nil {
		s.quarkFailure(w, "查询扫码状态失败", err)
		return
	}
	if res.Status == "authorized" {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
			defer cancel()
			s.quark.UpdateLabel(ctx)
		}()
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleQuarkRefresh(w http.ResponseWriter, r *http.Request) {
	if err := s.quark.RefreshNow(r.Context()); err != nil {
		s.quarkFailure(w, "刷新夸克登录状态失败", err)
		return
	}
	writeJSON(w, http.StatusOK, s.quark.Status())
}

func (s *Server) handleQuarkDisconnect(w http.ResponseWriter, r *http.Request) {
	if err := s.quark.ClearAccount(); err != nil {
		s.serverError(w, "断开夸克账号失败", err)
		return
	}
	writeJSON(w, http.StatusOK, s.quark.Status())
}

func (s *Server) handleQuarkFiles(w http.ResponseWriter, r *http.Request) {
	acct := s.quark.Status()
	if !acct.Connected {
		writeError(w, http.StatusConflict, quark.ErrNotLoggedIn.Error())
		return
	}
	if acct.ReauthNeeded {
		writeError(w, http.StatusConflict, quark.ErrReauthNeeded.Error())
		return
	}
	parent := strings.TrimSpace(r.URL.Query().Get("parent_fid"))
	if parent == "" {
		parent = "0"
	}
	if len(parent) > 128 || strings.ContainsAny(parent, " \t\r\n/\\") {
		writeError(w, http.StatusBadRequest, "目录 FID 无效")
		return
	}
	files, err := s.quark.ListAll(r.Context(), parent)
	if err != nil {
		s.quarkFailure(w, "浏览夸克目录失败", err)
		return
	}
	folders := make([]map[string]string, 0)
	for _, f := range files {
		if f.Directory() {
			folders = append(folders, map[string]string{"fid": f.FID, "name": f.Name})
		}
	}
	sort.SliceStable(folders, func(i, j int) bool { return folders[i]["name"] < folders[j]["name"] })
	writeJSON(w, http.StatusOK, map[string]any{"parent_fid": parent, "folders": folders, "total_entries": len(files)})
}
