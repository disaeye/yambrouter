package gen

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/yambrouter/yambrouter/internal/driver"
	"github.com/yambrouter/yambrouter/internal/model"
)

// Upstream is the upstream contract of a generation task.
type Upstream interface {
	// Submit forwards the original request body to the upstream.
	Submit(ctx context.Context, p model.Provider, path string, body []byte) ([]byte, error)
	// Poll queries the upstream task state.
	Poll(ctx context.Context, p model.Provider, path string) ([]byte, error)
	// Cancel asks the upstream to stop the task.
	Cancel(ctx context.Context, p model.Provider, path string) error
	// Download fetches an artifact so it can be stored locally.
	Download(ctx context.Context, p model.Provider, url string) ([]byte, string, error)
}

// Store persists tasks and their transitions.
type Store interface {
	SaveGenerationTask(task *GenerationTask) error
	GetGenerationTask(id string) (*GenerationTask, error)
	ListGenerationTasks(filter TaskFilter) ([]GenerationTask, int, error)
	FindGenerationTaskByIdempotencyKey(key, apiKeyID string) (*GenerationTask, error)
	SaveGenerationTaskEvent(event TaskEvent) error
	ListGenerationTaskEvents(taskID string) ([]TaskEvent, error)
	// DeleteGenerationTask removes a task and its history.
	DeleteGenerationTask(id string) error
	// OldestGenerationTasks returns the least recently created tasks, oldest
	// first, so the caller can reclaim their stored artifacts.
	OldestGenerationTasks(limit int) ([]GenerationTask, error)
}

// Options configures the executor.
type Options struct {
	// Store persists tasks. Required.
	Store Store
	// Upstream talks to the generation providers.
	Upstream Upstream
	// MediaDir is where artifacts are written. Empty disables localization.
	MediaDir string
	// MaxPromptChars bounds the stored prompt length.
	MaxPromptChars int
	// TaskTTL bounds how long a task may stay unfinished.
	TaskTTL time.Duration
	// MaxMediaBytes caps the total size of the stored artifacts.
	//
	// Upstream artifact URLs expire, so a task that is not downloaded within
	// its lifetime loses its artifact. The cap keeps the media directory from
	// growing without bound; the oldest tasks are reclaimed first.
	MaxMediaBytes int64
	// Now supplies the current time; nil means time.Now.
	Now func() time.Time
	// OnStateChange is notified whenever a task changes state.
	OnStateChange func(task *GenerationTask)
}

// Executor runs generation tasks.
type Executor struct {
	opts Options
}

// NewExecutor creates an executor.
func NewExecutor(opts Options) *Executor {
	if opts.MaxPromptChars <= 0 {
		opts.MaxPromptChars = 2000
	}
	if opts.TaskTTL <= 0 {
		opts.TaskTTL = 30 * time.Minute
	}
	if opts.MaxMediaBytes <= 0 {
		opts.MaxMediaBytes = 2 << 30 // 2 GiB
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	return &Executor{opts: opts}
}

// SubmitRequest describes a generation submission.
type SubmitRequest struct {
	// Kind is "image" or "video".
	Kind string
	// Mode is "sync" or "async".
	Mode string
	// Model is the requested model name.
	Model string
	// Prompt is the generation prompt.
	Prompt string
	// Body is the original request body, forwarded unchanged.
	Body []byte
	// Provider is the channel the router selected.
	Provider model.Provider
	// MediaSpec is the channel's generation declaration.
	MediaSpec driver.MediaSpec
	// RequestID correlates the task with the audit log.
	RequestID string
	// APIKeyID is the calling key.
	APIKeyID string
	// IdempotencyKey makes a repeated submission return the same task.
	IdempotencyKey string
}

// Submit forwards a generation request and records the task.
//
// A repeated submission with the same idempotency key returns the existing
// task instead of paying the upstream twice.
func (e *Executor) Submit(ctx context.Context, req SubmitRequest) (*GenerationTask, error) {
	if req.IdempotencyKey != "" {
		existing, err := e.opts.Store.FindGenerationTaskByIdempotencyKey(req.IdempotencyKey, req.APIKeyID)
		if err != nil {
			return nil, err
		}
		if existing != nil {
			return existing, nil
		}
	}
	now := e.opts.Now()
	task := &GenerationTask{
		ID:             "gen_" + newID(),
		RequestID:      req.RequestID,
		Kind:           req.Kind,
		Mode:           req.Mode,
		Model:          req.Model,
		Prompt:         truncateText(req.Prompt, e.opts.MaxPromptChars),
		State:          TaskSubmitted,
		ProviderID:     req.Provider.ID,
		ProviderName:   req.Provider.Name,
		APIKeyID:       req.APIKeyID,
		IdempotencyKey: req.IdempotencyKey,
		CreatedAt:      now,
		UpdatedAt:      now,
		Extra:          map[string]any{},
	}
	path, err := e.submitPath(req)
	if err != nil {
		return nil, err
	}
	body, err := e.opts.Upstream.Submit(ctx, req.Provider, path, req.Body)
	if err != nil {
		e.fail(task, TaskSubmitted, err.Error())
		return task, err
	}
	var decoded any
	dec := json.NewDecoder(strings.NewReader(string(body)))
	dec.UseNumber()
	if decodeErr := dec.Decode(&decoded); decodeErr != nil {
		e.fail(task, TaskSubmitted, "上游响应不是 JSON: "+decodeErr.Error())
		return task, fmt.Errorf("%s", task.Error)
	}
	if req.Mode == "async" {
		if err := e.bindAsync(task, req, decoded); err != nil {
			e.fail(task, TaskSubmitted, err.Error())
			return task, err
		}
		if err := e.opts.Store.SaveGenerationTask(task); err != nil {
			return nil, err
		}
		e.record(task, TaskSubmitted, task.State, "")
		e.notify(task)
		return task, nil
	}
	if err := e.finishSync(ctx, task, req, decoded); err != nil {
		e.fail(task, TaskSubmitted, err.Error())
		e.notify(task)
		return task, err
	}
	if err := e.opts.Store.SaveGenerationTask(task); err != nil {
		return nil, err
	}
	e.record(task, TaskSubmitted, task.State, "")
	e.notify(task)
	return task, nil
}

// fail records a task that could not complete.
func (e *Executor) fail(task *GenerationTask, from TaskState, message string) {
	task.State = TaskFailed
	task.Error = message
	task.UpdatedAt = e.opts.Now()
	finished := e.opts.Now()
	task.FinishedAt = &finished
	task.NextPollAt = nil
	_ = e.opts.Store.SaveGenerationTask(task)
	e.record(task, from, TaskFailed, message)
}

// submitPath resolves the upstream path for the requested generation.
func (e *Executor) submitPath(req SubmitRequest) (string, error) {
	switch req.Kind {
	case "image":
		spec := req.MediaSpec.ImageSpec()
		if spec == nil {
			return "", fmt.Errorf("渠道 %s 不支持生图", req.Provider.ID)
		}
		if req.Mode == "edit" && spec.EditPath != "" {
			return spec.EditPath, nil
		}
		return spec.Path, nil
	case "video":
		spec := req.MediaSpec.VideoSpec()
		if spec == nil {
			return "", fmt.Errorf("渠道 %s 不支持生视频", req.Provider.ID)
		}
		return spec.Path, nil
	default:
		return "", fmt.Errorf("未知的生成类型 %q", req.Kind)
	}
}

// bindAsync records the upstream task binding and the first poll time.
func (e *Executor) bindAsync(task *GenerationTask, req SubmitRequest, decoded any) error {
	spec := req.MediaSpec.VideoSpec()
	if spec == nil || spec.Poll == nil {
		return fmt.Errorf("异步生成缺少轮询声明")
	}
	taskID := ""
	if spec.TaskID != "" {
		value, ok := driver.ResolvePath(decoded, spec.TaskID)
		if !ok {
			return fmt.Errorf("上游响应缺少任务号 %s", spec.TaskID)
		}
		taskID = strings.TrimSpace(fmt.Sprint(value))
	}
	if taskID == "" {
		return fmt.Errorf("上游任务号为空")
	}
	task.Upstream = UpstreamBinding{
		ProviderID: req.Provider.ID,
		TaskID:     taskID,
		PollPath:   strings.ReplaceAll(spec.Poll.Path, "{task_id}", taskID),
	}
	if spec.Cancel != nil {
		task.Upstream.CancelPath = strings.ReplaceAll(spec.Cancel.Path, "{task_id}", taskID)
	}
	task.State = TaskRunning
	task.UpdatedAt = e.opts.Now()
	next := e.opts.Now().Add(pollDelay(0))
	task.NextPollAt = &next
	// The task keeps the declaration it was submitted with. A plugin edited
	// while the job runs must not break the tracking of a job that is already
	// in flight.
	e.rememberMediaSpec(task, req.MediaSpec)
	return nil
}

// rememberMediaSpec stores the generation declaration on the task.
func (e *Executor) rememberMediaSpec(task *GenerationTask, spec driver.MediaSpec) {
	if task.Extra == nil {
		task.Extra = map[string]any{}
	}
	blob, err := json.Marshal(spec)
	if err != nil {
		return
	}
	var decoded map[string]any
	if err := json.Unmarshal(blob, &decoded); err != nil {
		return
	}
	task.Extra["media_spec"] = decoded
}

// mediaSpecForTask returns the declaration a task was submitted with.
//
// The stored declaration wins over the channel's current one: a job already
// accepted by an upstream must keep being polled with the rules it started
// with, even if the plugin is edited in the meantime.
func mediaSpecForTask(task *GenerationTask, fallback driver.MediaSpec) driver.MediaSpec {
	if task.Extra == nil {
		return fallback
	}
	blob, ok := task.Extra["media_spec"]
	if !ok {
		return fallback
	}
	encoded, err := json.Marshal(blob)
	if err != nil {
		return fallback
	}
	var spec driver.MediaSpec
	if err := json.Unmarshal(encoded, &spec); err != nil {
		return fallback
	}
	if spec.Video == nil && spec.Image == nil {
		return fallback
	}
	return spec
}

// finishSync extracts artifacts from a synchronous response.
func (e *Executor) finishSync(ctx context.Context, task *GenerationTask, req SubmitRequest, decoded any) error {
	spec := req.MediaSpec.ImageSpec()
	if spec == nil {
		return fmt.Errorf("渠道 %s 不支持生图", req.Provider.ID)
	}
	urls := collectStrings(decoded, spec.Artifacts)
	b64 := collectStrings(decoded, spec.ArtifactsBase64)
	if len(urls) == 0 && len(b64) == 0 {
		if message := collectStrings(decoded, spec.Error); len(message) > 0 {
			return fmt.Errorf("%s", message[0])
		}
		return fmt.Errorf("上游响应中没有产物")
	}
	artifacts := make([]Artifact, 0, len(urls)+len(b64))
	for _, url := range urls {
		artifacts = append(artifacts, Artifact{Type: task.Kind, URL: url})
	}
	for _, encoded := range b64 {
		artifacts = append(artifacts, Artifact{Type: task.Kind, URL: "data:image/png;base64," + encoded})
	}
	if err := e.localize(ctx, req.Provider, task, artifacts); err != nil {
		return err
	}
	task.Artifacts = artifacts
	task.Consumed = readConsumed(decoded, req.MediaSpec.Consumed)
	task.State = TaskSucceeded
	task.Progress = 100
	task.UpdatedAt = e.opts.Now()
	finished := e.opts.Now()
	task.FinishedAt = &finished
	return nil
}

// localize downloads artifacts into the local media directory.
//
// Upstream URLs usually expire, so keeping only the URL would leave the gallery
// broken a day later.
func (e *Executor) localize(ctx context.Context, p model.Provider, task *GenerationTask, artifacts []Artifact) error {
	if e.opts.MediaDir == "" {
		return nil
	}
	dir := filepath.Join(e.opts.MediaDir, task.ID)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	for i := range artifacts {
		artifact := &artifacts[i]
		if strings.HasPrefix(artifact.URL, "data:") {
			continue
		}
		if !strings.HasPrefix(artifact.URL, "http://") && !strings.HasPrefix(artifact.URL, "https://") {
			continue
		}
		body, mime, err := e.opts.Upstream.Download(ctx, p, artifact.URL)
		if err != nil {
			// A failed download must not fail the whole task: the upstream URL
			// is still recorded and may be fetched again later.
			continue
		}
		name := fmt.Sprintf("%d%s", i, extensionFor(mime))
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, body, 0o644); err != nil {
			continue
		}
		sum := sha256.Sum256(body)
		artifact.LocalPath = path
		artifact.MIME = mime
		artifact.Bytes = int64(len(body))
		artifact.SHA256 = hex.EncodeToString(sum[:])
	}
	// The directory grew, so the budget may now be exceeded.
	e.reclaimMedia()
	return nil
}

// reclaimMedia removes the oldest artifacts until the media directory fits the
// budget.
//
// The upstream artifact URL expires, so a task whose file is reclaimed keeps
// only the upstream address: the gallery shows it as unavailable rather than
// serving a stale or missing file.
func (e *Executor) reclaimMedia() {
	if e.opts.MediaDir == "" || e.opts.MaxMediaBytes <= 0 {
		return
	}
	used := mediaDirSize(e.opts.MediaDir)
	if used <= e.opts.MaxMediaBytes {
		return
	}
	tasks, err := e.opts.Store.OldestGenerationTasks(200)
	if err != nil {
		return
	}
	for i := range tasks {
		if used <= e.opts.MaxMediaBytes {
			return
		}
		task := tasks[i]
		if !task.State.Terminal() {
			// An unfinished task may still be polled, so its artifact stays.
			continue
		}
		for _, artifact := range task.Artifacts {
			if artifact.LocalPath == "" {
				continue
			}
			info, statErr := os.Stat(artifact.LocalPath)
			if statErr != nil {
				continue
			}
			if removeErr := os.Remove(artifact.LocalPath); removeErr == nil {
				used -= info.Size()
			}
		}
		dir := filepath.Join(e.opts.MediaDir, task.ID)
		_ = os.Remove(dir)
	}
}

// mediaDirSize sums the size of every stored artifact.
func mediaDirSize(dir string) int64 {
	var total int64
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0
	}
	for _, entry := range entries {
		info, err := entry.Info()
		if err != nil {
			continue
		}
		if entry.IsDir() {
			total += mediaDirSize(filepath.Join(dir, entry.Name()))
			continue
		}
		total += info.Size()
	}
	return total
}

// readConsumed 读取上游回报的本次消耗。
//
// 上游回报与网关计价是两本账：前者是对方的，后者是自己的。分开记录才能
// 在两者不一致时发现计费偏差。
func readConsumed(decoded any, spec *driver.MediaConsumedSpec) *ConsumedAmount {
	if spec == nil || spec.Amount == "" {
		return nil
	}
	value, ok := driver.ResolvePath(decoded, spec.Amount)
	if !ok {
		return nil
	}
	amount, ok := toFloat(value)
	if !ok {
		return nil
	}
	return &ConsumedAmount{Amount: amount, Unit: spec.Unit, Currency: spec.Currency}
}

// toFloat 把 JSON 值转换为数字。
func toFloat(value any) (float64, bool) {
	switch v := value.(type) {
	case json.Number:
		f, err := v.Float64()
		return f, err == nil
	case float64:
		return v, true
	case int:
		return float64(v), true
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
		return f, err == nil
	default:
		return 0, false
	}
}

// extensionFor guesses a file extension from a MIME type.
func extensionFor(mime string) string {
	switch {
	case strings.Contains(mime, "png"):
		return ".png"
	case strings.Contains(mime, "jpeg"), strings.Contains(mime, "jpg"):
		return ".jpg"
	case strings.Contains(mime, "webp"):
		return ".webp"
	case strings.Contains(mime, "gif"):
		return ".gif"
	case strings.Contains(mime, "mp4"):
		return ".mp4"
	case strings.Contains(mime, "webm"):
		return ".webm"
	default:
		return ".bin"
	}
}

// Poll advances one asynchronous task.
func (e *Executor) Poll(ctx context.Context, task *GenerationTask, p model.Provider, mediaSpec driver.MediaSpec) error {
	if task.Upstream.TaskID == "" {
		return fmt.Errorf("任务 %s 没有上游绑定", task.ID)
	}
	spec := mediaSpecForTask(task, mediaSpec)
	video := spec.VideoSpec()
	if video == nil || video.Poll == nil {
		return fmt.Errorf("渠道 %s 没有轮询声明", p.ID)
	}
	body, err := e.opts.Upstream.Poll(ctx, p, task.Upstream.PollPath)
	if err != nil {
		e.scheduleNextPoll(task)
		return err
	}
	var decoded any
	dec := json.NewDecoder(strings.NewReader(string(body)))
	dec.UseNumber()
	if err := dec.Decode(&decoded); err != nil {
		e.scheduleNextPoll(task)
		return fmt.Errorf("轮询响应不是 JSON: %w", err)
	}
	state := e.mapState(decoded, video.Poll)
	if progress := collectNumber(decoded, video.Poll.Progress); progress > task.Progress {
		task.Progress = progress
	}
	switch state {
	case TaskSucceeded:
		urls := collectStrings(decoded, video.Poll.Artifacts)
		if len(urls) == 0 {
			if message := collectStrings(decoded, video.Poll.Error); len(message) > 0 {
				task.State = TaskFailed
				task.Error = message[0]
				break
			}
			task.State = TaskFailed
			task.Error = "上游任务成功但没有产物"
			break
		}
		artifacts := make([]Artifact, 0, len(urls))
		for _, url := range urls {
			artifacts = append(artifacts, Artifact{Type: task.Kind, URL: url})
		}
		if err := e.localize(ctx, p, task, artifacts); err != nil {
			return err
		}
		task.Artifacts = artifacts
		task.Consumed = readConsumed(decoded, mediaSpecForTask(task, mediaSpec).Consumed)
		task.State = TaskSucceeded
		task.Progress = 100
	case TaskFailed:
		message := ""
		if found := collectStrings(decoded, video.Poll.Error); len(found) > 0 {
			message = found[0]
		}
		if message == "" {
			message = "上游任务失败"
		}
		task.State = TaskFailed
		task.Error = message
	default:
		task.State = TaskRunning
	}
	task.PollCount++
	task.UpdatedAt = e.opts.Now()
	if task.State.Terminal() {
		finished := e.opts.Now()
		task.FinishedAt = &finished
		task.NextPollAt = nil
	} else {
		e.scheduleNextPoll(task)
	}
	if err := e.opts.Store.SaveGenerationTask(task); err != nil {
		return err
	}
	e.record(task, "", task.State, task.Error)
	e.notify(task)
	return nil
}

// scheduleNextPoll computes the next poll time with exponential backoff.
func (e *Executor) scheduleNextPoll(task *GenerationTask) {
	next := e.opts.Now().Add(pollDelay(task.PollCount))
	task.NextPollAt = &next
}

// pollDelay returns the backoff interval for a poll attempt.
func pollDelay(attempt int) time.Duration {
	delays := []time.Duration{5 * time.Second, 10 * time.Second, 20 * time.Second, 40 * time.Second, 60 * time.Second}
	if attempt < 0 {
		attempt = 0
	}
	if attempt >= len(delays) {
		return delays[len(delays)-1]
	}
	return delays[attempt]
}

// mapState maps an upstream status word to a canonical task state.
func (e *Executor) mapState(decoded any, poll *driver.MediaPollSpec) TaskState {
	if poll.Status == "" {
		return TaskRunning
	}
	value, ok := driver.ResolvePath(decoded, poll.Status)
	if !ok {
		return TaskRunning
	}
	word := strings.ToLower(strings.TrimSpace(fmt.Sprint(value)))
	for state, candidates := range poll.StatusMap {
		for _, candidate := range candidates {
			if word == strings.ToLower(candidate) {
				return TaskState(state)
			}
		}
	}
	// An unknown status means the upstream is still working: continuing to
	// poll is the safe default, and the task expires if it never resolves.
	return TaskRunning
}

// Cancel stops a task.
func (e *Executor) Cancel(ctx context.Context, task *GenerationTask, p model.Provider) error {
	if task.State.Terminal() {
		return fmt.Errorf("任务已结束")
	}
	if task.Upstream.CancelPath != "" {
		if err := e.opts.Upstream.Cancel(ctx, p, task.Upstream.CancelPath); err != nil {
			return err
		}
	}
	task.State = TaskCancelled
	task.UpdatedAt = e.opts.Now()
	finished := e.opts.Now()
	task.FinishedAt = &finished
	task.NextPollAt = nil
	if err := e.opts.Store.SaveGenerationTask(task); err != nil {
		return err
	}
	e.record(task, "", TaskCancelled, "")
	e.notify(task)
	return nil
}

// expired reports whether a task has outlived its tracking window.
//
// The window is measured from the moment the task was created, so a task that
// the upstream never resolves stops being polled instead of retrying forever.
func (e *Executor) expired(task *GenerationTask, now time.Time) bool {
	ttl := e.opts.TaskTTL
	if ttl <= 0 {
		return false
	}
	return now.Sub(task.CreatedAt) > ttl
}

// Expire marks a task that outlived its tracking window.
func (e *Executor) Expire(task *GenerationTask) error {
	if task.State.Terminal() {
		return nil
	}
	task.State = TaskExpired
	task.Error = "超过任务跟踪时限"
	task.UpdatedAt = e.opts.Now()
	finished := e.opts.Now()
	task.FinishedAt = &finished
	task.NextPollAt = nil
	if err := e.opts.Store.SaveGenerationTask(task); err != nil {
		return err
	}
	e.record(task, "", TaskExpired, task.Error)
	e.notify(task)
	return nil
}

// record writes a state transition.
func (e *Executor) record(task *GenerationTask, from, to TaskState, message string) {
	event := TaskEvent{
		TaskID: task.ID, From: from, To: to,
		Progress: task.Progress, Message: message, CreatedAt: e.opts.Now(),
	}
	_ = e.opts.Store.SaveGenerationTaskEvent(event)
}

// notify reports a state change to the observer.
func (e *Executor) notify(task *GenerationTask) {
	if e.opts.OnStateChange != nil {
		e.opts.OnStateChange(task)
	}
}

// collectStrings reads every string found at a path.
//
// The path may address a single value, an array element, or every element of
// an array; all three shapes appear across vendors, so all are accepted.
func collectStrings(decoded any, path string) []string {
	if path == "" {
		return nil
	}
	var out []string
	for _, value := range driver.ResolvePathAll(decoded, path) {
		switch v := value.(type) {
		case string:
			if v != "" {
				out = append(out, v)
			}
		case []any:
			for _, item := range v {
				if text, ok := item.(string); ok && text != "" {
					out = append(out, text)
				}
			}
		}
	}
	return out
}

// collectNumber reads a numeric value at a path.
func collectNumber(decoded any, path string) float64 {
	if path == "" {
		return 0
	}
	value, ok := driver.ResolvePath(decoded, path)
	if !ok {
		return 0
	}
	switch v := value.(type) {
	case json.Number:
		f, _ := v.Float64()
		return f
	case float64:
		return v
	case int:
		return float64(v)
	case string:
		var f float64
		if _, err := fmt.Sscanf(v, "%g", &f); err == nil {
			return f
		}
	}
	return 0
}

// truncateText shortens text to a maximum length.
func truncateText(text string, limit int) string {
	if limit <= 0 || len(text) <= limit {
		return text
	}
	return text[:limit]
}

// newID returns a unique task identifier.
func newID() string {
	buf := make([]byte, 12)
	if _, err := rand.Read(buf); err != nil {
		return fmt.Sprintf("%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(buf)
}
