package driver

import (
	"fmt"
	"strings"
)

// MediaKind 是生成类请求的类型。
type MediaKind string

const (
	MediaImage MediaKind = "image"
	MediaVideo MediaKind = "video"
)

// MediaSpec 声明一个渠道支持的生成类能力。
//
// 生成类接口没有跨厂商统一的协议，因此这里不引入归一层：
// 请求体直通上游，响应侧按声明的路径取值并归一为规范任务模型。
type MediaSpec struct {
	// Kinds 列出该渠道支持的生成类型。
	Kinds []string `json:"kinds,omitempty"`
	// Image 声明文生图与图生图。
	Image *MediaImageSpec `json:"image,omitempty"`
	// Video 声明文生视频与图生视频。
	Video *MediaVideoSpec `json:"video,omitempty"`
	// Consumed 声明上游返回的本次消耗在响应中的位置。
	//
	// 部分上游在生成响应里回报本次消耗的点数或额度。与网关自己的计价表
	// 分开记录，因为两者含义不同：计价表是网关的账，上游回报是对方的账。
	// 两者不一致时才能发现上游计费与预期不符。
	Consumed *MediaConsumedSpec `json:"consumed,omitempty"`
}

// MediaConsumedSpec 声明上游回报的本次消耗。
type MediaConsumedSpec struct {
	// Amount 是消耗数额的路径。
	Amount string `json:"amount"`
	// Unit 是消耗单位：points / credits / tokens / currency。
	Unit string `json:"unit,omitempty"`
	// Currency 是金额单位，仅当 unit 为 currency 时有意义。
	Currency string `json:"currency,omitempty"`
}

// MediaImageSpec 声明生图能力。
type MediaImageSpec struct {
	// Mode 为 "sync" 时上游直接返回产物，"async" 时返回任务号。
	Mode string `json:"mode,omitempty"`
	// Path 生图路径。
	Path string `json:"path,omitempty"`
	// EditPath 图生图路径；为空时图生图复用 Path。
	EditPath string `json:"edit_path,omitempty"`
	// Artifacts 是产物地址的路径，支持数组下标。
	Artifacts string `json:"artifacts,omitempty"`
	// ArtifactsBase64 是 base64 产物的路径。
	ArtifactsBase64 string `json:"artifacts_b64,omitempty"`
	// Error 是错误消息路径。
	Error string `json:"error,omitempty"`
}

// MediaVideoSpec 声明视频能力。
type MediaVideoSpec struct {
	// Mode 为 "sync" 或 "async"。
	Mode string `json:"mode,omitempty"`
	// Path 提交路径。
	Path string `json:"path,omitempty"`
	// TaskID 是上游任务号路径。
	TaskID string `json:"task_id,omitempty"`
	// Poll 声明轮询方式。
	Poll *MediaPollSpec `json:"poll,omitempty"`
	// Cancel 声明取消接口。
	Cancel *MediaCancelSpec `json:"cancel,omitempty"`
	// Error 是错误消息路径。
	Error string `json:"error,omitempty"`
}

// MediaPollSpec 声明轮询接口。
type MediaPollSpec struct {
	// Path 是轮询路径，{task_id} 会被替换为上游任务号。
	Path string `json:"path"`
	// Status 是状态字段路径。
	Status string `json:"status"`
	// StatusMap 把上游状态词映射为规范状态。
	StatusMap map[string][]string `json:"status_map,omitempty"`
	// Artifacts 是产物地址路径。
	Artifacts string `json:"artifacts,omitempty"`
	// Progress 是进度百分比路径。
	Progress string `json:"progress,omitempty"`
	// Error 是错误消息路径。
	Error string `json:"error,omitempty"`
}

// MediaCancelSpec 声明取消接口。
type MediaCancelSpec struct {
	Method string `json:"method,omitempty"`
	Path   string `json:"path"`
}

// KindList 返回该渠道支持的生成类型。
func (m MediaSpec) KindList() []MediaKind {
	out := make([]MediaKind, 0, len(m.Kinds))
	for _, kind := range m.Kinds {
		switch MediaKind(kind) {
		case MediaImage:
			out = append(out, MediaImage)
		case MediaVideo:
			out = append(out, MediaVideo)
		}
	}
	return out
}

// SupportsKind 报告该渠道是否支持某种生成类型。
func (m MediaSpec) SupportsKind(kind MediaKind) bool {
	for _, supported := range m.KindList() {
		if supported == kind {
			return true
		}
	}
	return false
}

// ImageSpec 返回生图声明。
func (m MediaSpec) ImageSpec() *MediaImageSpec {
	if m.Image == nil {
		return nil
	}
	return m.Image
}

// VideoSpec 返回视频声明。
func (m MediaSpec) VideoSpec() *MediaVideoSpec {
	if m.Video == nil {
		return nil
	}
	return m.Video
}

// Validate 校验生成能力声明。
func (m *MediaSpec) Validate(driverID string) error {
	if m == nil {
		return nil
	}
	for _, kind := range m.Kinds {
		switch MediaKind(kind) {
		case MediaImage, MediaVideo:
		default:
			return fmt.Errorf("driver %s: unknown media kind %q", driverID, kind)
		}
	}
	if m.Image != nil {
		if strings.TrimSpace(m.Image.Path) == "" {
			return fmt.Errorf("driver %s: media.image.path is required", driverID)
		}
		switch m.Image.Mode {
		case "", "sync", "async":
		default:
			return fmt.Errorf("driver %s: media.image.mode must be sync or async", driverID)
		}
	}
	if m.Video != nil {
		if strings.TrimSpace(m.Video.Path) == "" {
			return fmt.Errorf("driver %s: media.video.path is required", driverID)
		}
		switch m.Video.Mode {
		case "", "sync", "async":
		default:
			return fmt.Errorf("driver %s: media.video.mode must be sync or async", driverID)
		}
		if m.Video.Mode == "async" {
			if m.Video.Poll == nil || strings.TrimSpace(m.Video.Poll.Path) == "" {
				return fmt.Errorf("driver %s: media.video.poll.path is required for async video", driverID)
			}
			if strings.TrimSpace(m.Video.TaskID) == "" {
				return fmt.Errorf("driver %s: media.video.task_id is required for async video", driverID)
			}
		}
	}
	return nil
}
