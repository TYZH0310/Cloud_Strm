package syncer

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"cloudstrm/internal/store"
)

const ManifestVersion = 1

const (
	KindStrm    = "strm"
	KindSidecar = "sidecar"
)

// ManifestEntry records a local file created or adopted by this task. Cleanup
// only ever considers paths present in this list.
type ManifestEntry struct {
	Kind            string `json:"kind"`
	RelPath         string `json:"rel_path"`    // local path relative to task.OutputDir
	RemotePath      string `json:"remote_path"` // source path relative to task.RootFID
	SourceFID       string `json:"source_fid"`
	SourceSize      int64  `json:"source_size"`
	SourceUpdatedAt int64  `json:"source_updated_at"`
	LocalSize       int64  `json:"local_size"`
	StreamURL       string `json:"stream_url,omitempty"`
}

type Manifest struct {
	Version int                      `json:"version"`
	TaskID  string                   `json:"task_id"`
	Entries map[string]ManifestEntry `json:"entries"`
}

func manifestKey(kind, rel string) string { return kind + ":" + rel }

func newManifest(taskID string) Manifest {
	return Manifest{Version: ManifestVersion, TaskID: taskID, Entries: make(map[string]ManifestEntry)}
}

func loadManifest(path, taskID string) (Manifest, error) {
	raw, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return newManifest(taskID), nil
	}
	if err != nil {
		return Manifest{}, fmt.Errorf("读取本任务清单失败: %w", err)
	}
	var m Manifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return Manifest{}, fmt.Errorf("本任务清单损坏，为安全起见已中止（请检查 %s）", path)
	}
	if m.Version != ManifestVersion || m.TaskID != taskID {
		return Manifest{}, fmt.Errorf("本任务清单版本或归属不匹配，已中止")
	}
	if m.Entries == nil {
		m.Entries = make(map[string]ManifestEntry)
	}
	for k, e := range m.Entries {
		if (e.Kind != KindStrm && e.Kind != KindSidecar) || k != manifestKey(e.Kind, e.RelPath) {
			return Manifest{}, fmt.Errorf("本任务清单包含无效条目，已中止")
		}
		if err := ValidateRelativeRemotePath(e.RelPath); err != nil {
			return Manifest{}, fmt.Errorf("本任务清单包含不安全路径，已中止")
		}
	}
	return m, nil
}

func saveManifest(path string, m Manifest) error {
	raw, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	return store.WriteFileAtomic(path, append(raw, '\n'), 0o600)
}

func manifestPath(dataDir, taskID string) string {
	return filepath.Join(dataDir, "tasks", taskID, "manifest.json")
}

func runsPath(dataDir, taskID string) string {
	return filepath.Join(dataDir, "tasks", taskID, "runs.json")
}
