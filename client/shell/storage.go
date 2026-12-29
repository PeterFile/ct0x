package shell

import (
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

type storage struct {
	mu       sync.Mutex
	filename string
	values   map[string]string
}

func allowedKey(key string) bool {
	return key == "aw:v1:locale" || key == "aw:v1:event-cursor" || key == "aw:v1:writes" ||
		strings.HasPrefix(key, "aw:v1:draft:") || strings.HasPrefix(key, "aw:v1:answer:") || strings.HasPrefix(key, "aw:v1:create:")
}

func (s *storage) load(filename string) error {
	s.filename = filename
	data, err := os.ReadFile(filename)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if err = json.Unmarshal(data, &s.values); err != nil {
		return err
	}
	if s.values == nil {
		return errors.New("缺少客户端记录")
	}
	for key, value := range s.values {
		if !allowedKey(key) || !json.Valid([]byte(value)) {
			return errors.New("客户端记录无效")
		}
	}
	return nil
}

func (s *storage) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		s.mu.Lock()
		data, _ := json.Marshal(s.values)
		s.mu.Unlock()
		w.Write(data)
		return
	}
	if r.Method != http.MethodPut || s.filename == "" {
		http.Error(w, "无法更改客户端记录", http.StatusForbidden)
		return
	}
	var update struct {
		Key   string          `json:"key"`
		Value json.RawMessage `json:"value"`
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<20))
	decoder.DisallowUnknownFields()
	var value *string
	if decoder.Decode(&update) != nil || decoder.Decode(new(any)) != io.EOF || !allowedKey(update.Key) ||
		json.Unmarshal(update.Value, &value) != nil || value != nil && !json.Valid([]byte(*value)) {
		http.Error(w, "客户端记录无效", http.StatusBadRequest)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if r.Context().Err() != nil {
		return
	}
	next := maps.Clone(s.values)
	if value == nil {
		delete(next, update.Key)
	} else {
		next[update.Key] = *value
	}
	if SaveJSON(s.filename, next) != nil {
		http.Error(w, "客户端记录保存失败", http.StatusInternalServerError)
		return
	}
	s.values = next
	w.WriteHeader(http.StatusNoContent)
}

func SaveJSON(filename string, values any) error {
	dir := filepath.Dir(filename)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".state-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err = json.NewEncoder(tmp).Encode(values); err == nil {
		err = tmp.Sync()
	}
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp.Name(), filename)
}
