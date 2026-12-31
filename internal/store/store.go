package store

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const StateVersion = 1

// State is the small, non-secret-heavy control-plane database. Tokens are
// stored here too, but the file is written with owner-only permissions.
type State struct {
	Version    int      `json:"version"`
	Admin      *Admin   `json:"admin,omitempty"`
	DeviceID   string   `json:"device_id"`
	Account    *Account `json:"account,omitempty"`
	Tasks      []Task   `json:"tasks"`
	NextTaskID int64    `json:"next_task_id"`
}

type Admin struct {
	PasswordHash string    `json:"password_hash"`
	Salt         string    `json:"salt"`
	Iterations   int       `json:"iterations"`
	CreatedAt    time.Time `json:"created_at"`
}

type Account struct {
	AccessToken  string    `json:"access_token"`
	RefreshToken string    `json:"refresh_token"`
	ExpiresAt    time.Time `json:"expires_at"`
	UpdatedAt    time.Time `json:"updated_at"`
	Label        string    `json:"label,omitempty"`
	ReauthNeeded bool      `json:"reauth_needed,omitempty"`
}

// Store serialises every state mutation and atomically replaces state.json.
type Store struct {
	mu      sync.Mutex
	dir     string
	path    string
	state   State
	loadErr error
}

var ErrNotFound = errors.New("记录不存在")

func New(dir string) (*Store, error) {
	if dir == "" {
		return nil, errors.New("数据目录不能为空")
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(abs, 0o700); err != nil {
		return nil, err
	}
	s := &Store{dir: abs, path: filepath.Join(abs, "state.json"), state: State{Version: StateVersion}}
	raw, err := os.ReadFile(s.path)
	if err == nil {
		if err := json.Unmarshal(raw, &s.state); err != nil {
			return nil, errors.New("state.json 无法解析，请从备份恢复: " + err.Error())
		}
		if s.state.Version != StateVersion {
			return nil, errors.New("state.json 版本不受支持")
		}
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	if s.state.Tasks == nil {
		s.state.Tasks = []Task{}
	}
	if s.state.NextTaskID <= 0 {
		s.state.NextTaskID = 1
	}
	if s.state.DeviceID == "" {
		s.state.DeviceID = randomHex(16)
		if err := s.saveLocked(); err != nil {
			return nil, err
		}
	}
	return s, nil
}

func (s *Store) Dir() string { return s.dir }

// Snapshot returns a deep copy so callers never race with the store.
func (s *Store) Snapshot() State {
	s.mu.Lock()
	defer s.mu.Unlock()
	return cloneState(s.state)
}

func cloneState(st State) State {
	out := st
	if st.Admin != nil {
		a := *st.Admin
		out.Admin = &a
	}
	if st.Account != nil {
		a := *st.Account
		out.Account = &a
	}
	out.Tasks = make([]Task, len(st.Tasks))
	for i := range st.Tasks {
		out.Tasks[i] = cloneTask(st.Tasks[i])
	}
	return out
}

func (s *Store) saveLocked() error {
	raw, err := json.MarshalIndent(s.state, "", "  ")
	if err != nil {
		return err
	}
	return WriteFileAtomic(s.path, append(raw, '\n'), 0o600)
}

// WriteFileAtomic writes a temp file in the destination directory, fsyncs it,
// then renames it over the destination. The destination directory must exist.
func WriteFileAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".cloudstrm-*.tmp")
	if err != nil {
		return err
	}
	name := tmp.Name()
	ok := false
	defer func() {
		if !ok {
			_ = os.Remove(name)
		}
	}()
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(name, path); err != nil {
		return err
	}
	ok = true
	return nil
}

func (s *Store) EnsureDeviceID() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.state.DeviceID == "" {
		s.state.DeviceID = randomHex(16)
		if err := s.saveLocked(); err != nil {
			// The ID is still usable for this process; the next mutation retries.
			return s.state.DeviceID
		}
	}
	return s.state.DeviceID
}

var ErrAdminExists = errors.New("管理员已经初始化")
var ErrNotInitialized = errors.New("尚未初始化管理员")

func (s *Store) SetupAdmin(password string) error {
	if err := ValidatePassword(password); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.state.Admin != nil {
		return ErrAdminExists
	}
	h, err := HashPassword(password)
	if err != nil {
		return err
	}
	s.state.Admin = h
	return s.saveLocked()
}

func (s *Store) VerifyPassword(password string) (bool, error) {
	s.mu.Lock()
	admin := s.state.Admin
	s.mu.Unlock()
	if admin == nil {
		return false, ErrNotInitialized
	}
	return VerifyPassword(password, *admin), nil
}

func (s *Store) SetAccount(acc *Account) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	var c *Account
	if acc != nil {
		v := *acc
		c = &v
	}
	s.state.Account = c
	return s.saveLocked()
}

func (s *Store) GetAccount() *Account {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.state.Account == nil {
		return nil
	}
	a := *s.state.Account
	return &a
}

func (s *Store) ListTasks() []Task {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Task, len(s.state.Tasks))
	for i := range s.state.Tasks {
		out[i] = cloneTask(s.state.Tasks[i])
	}
	return out
}

func (s *Store) GetTask(id string) (Task, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.state.Tasks {
		if s.state.Tasks[i].ID == id {
			return cloneTask(s.state.Tasks[i]), true
		}
	}
	return Task{}, false
}

func (s *Store) CreateTask(t Task) (Task, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now().UTC()
	t.ID = formatTaskID(s.state.NextTaskID)
	s.state.NextTaskID++
	t.CreatedAt = now
	t.UpdatedAt = now
	s.state.Tasks = append(s.state.Tasks, cloneTask(t))
	if err := s.saveLocked(); err != nil {
		s.state.Tasks = s.state.Tasks[:len(s.state.Tasks)-1]
		s.state.NextTaskID--
		return Task{}, err
	}
	return cloneTask(t), nil
}

func (s *Store) UpdateTask(id string, t Task) (Task, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.state.Tasks {
		if s.state.Tasks[i].ID == id {
			old := s.state.Tasks[i]
			t.ID = old.ID
			t.CreatedAt = old.CreatedAt
			t.UpdatedAt = time.Now().UTC()
			s.state.Tasks[i] = cloneTask(t)
			if err := s.saveLocked(); err != nil {
				s.state.Tasks[i] = old
				return Task{}, err
			}
			return cloneTask(t), nil
		}
	}
	return Task{}, ErrNotFound
}

func (s *Store) DeleteTask(id string) (Task, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.state.Tasks {
		if s.state.Tasks[i].ID == id {
			old := s.state.Tasks[i]
			copy(s.state.Tasks[i:], s.state.Tasks[i+1:])
			s.state.Tasks = s.state.Tasks[:len(s.state.Tasks)-1]
			if err := s.saveLocked(); err != nil {
				restored := append(s.state.Tasks, Task{})
				copy(restored[i+1:], restored[i:])
				restored[i] = old
				s.state.Tasks = restored
				return Task{}, err
			}
			return cloneTask(old), nil
		}
	}
	return Task{}, ErrNotFound
}

func formatTaskID(n int64) string {
	const digits = "0123456789"
	// Six decimal digits are plenty for a home-lab instance and stay readable.
	b := []byte{'t', '0', '0', '0', '0', '0', '0'}
	for i := len(b) - 1; i >= 1; i-- {
		b[i] = digits[n%10]
		n /= 10
	}
	return string(b)
}
