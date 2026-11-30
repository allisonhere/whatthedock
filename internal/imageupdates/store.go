package imageupdates

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
)

type Store struct {
	Directory string
	memory    *memoryStore
}
type memoryStore struct {
	sync.Mutex
	records   map[string]Record
	operation sync.Mutex
}

func DemoStore() *Store { return &Store{memory: &memoryStore{records: map[string]Record{}}} }

type savedRecord struct {
	Version int
	Record  Record
}

func (s Store) Save(record Record) error {
	if s.memory != nil && validRecordID(record.ID) {
		s.memory.Lock()
		defer s.memory.Unlock()
		s.memory.records[record.ID] = record
		return nil
	}
	if !validRecordID(record.ID) || s.Directory == "" {
		return errors.New("rollback store is unavailable")
	}
	if err := os.MkdirAll(s.Directory, 0o700); err != nil {
		return err
	}
	file, err := os.CreateTemp(s.Directory, ".image-update-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	defer file.Close()
	if err := json.NewEncoder(file).Encode(savedRecord{1, record}); err != nil {
		return err
	}
	if err := file.Sync(); err != nil {
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	if err := os.Rename(file.Name(), filepath.Join(s.Directory, record.ID+".json")); err != nil {
		return err
	}
	dir, err := os.Open(s.Directory)
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}

func (s Store) History() ([]Record, error) {
	if s.memory != nil {
		s.memory.Lock()
		defer s.memory.Unlock()
		records := make([]Record, 0, len(s.memory.records))
		for _, record := range s.memory.records {
			records = append(records, record)
		}
		sort.Slice(records, func(i, j int) bool { return records[i].Time.After(records[j].Time) })
		return records, nil
	}
	if s.Directory == "" {
		return nil, nil
	}
	entries, err := os.ReadDir(s.Directory)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var records []Record
	var invalid bool
	for _, entry := range entries {
		id, ok := strings.CutSuffix(entry.Name(), ".json")
		if !ok || !validRecordID(id) || !entry.Type().IsRegular() {
			continue
		}
		record, err := s.Load(id)
		if err != nil {
			invalid = true
			continue
		}
		records = append(records, record)
	}
	sort.Slice(records, func(i, j int) bool { return records[i].Time.After(records[j].Time) })
	if invalid {
		return records, errors.New("some image update history could not be read")
	}
	return records, nil
}

func (s Store) Load(id string) (Record, error) {
	if !validRecordID(id) {
		return Record{}, errors.New("invalid rollback record ID")
	}
	if s.memory != nil {
		s.memory.Lock()
		defer s.memory.Unlock()
		record, ok := s.memory.records[id]
		if !ok {
			return Record{}, os.ErrNotExist
		}
		return record, nil
	}
	file, err := os.Open(filepath.Join(s.Directory, id+".json"))
	if err != nil {
		return Record{}, err
	}
	defer file.Close()
	var item savedRecord
	if err := json.NewDecoder(io.LimitReader(file, 8<<20)).Decode(&item); err != nil {
		return Record{}, err
	}
	if item.Version != 1 || item.Record.ID != id {
		return Record{}, errors.New("unsupported rollback record")
	}
	return item.Record, nil
}

func validRecordID(id string) bool {
	decoded, err := hex.DecodeString(id)
	return err == nil && len(decoded) == 16
}

func (s Store) Lock(daemon string) (func(), error) {
	if s.memory != nil {
		if !s.memory.operation.TryLock() {
			return nil, errors.New("another image update is active")
		}
		return s.memory.operation.Unlock, nil
	}
	if s.Directory == "" || daemon == "" {
		return nil, errors.New("rollback store or daemon identity is unavailable")
	}
	if err := os.MkdirAll(s.Directory, 0o700); err != nil {
		return nil, err
	}
	key := fmt.Sprintf("%x", sha256.Sum256([]byte(daemon)))
	file, err := os.OpenFile(filepath.Join(s.Directory, ".lock-"+key), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if lockUpdateFile(file) != nil {
		file.Close()
		return nil, errors.New("another image update is active or the history directory could not be locked")
	}
	return func() { _ = file.Close() }, nil
}
