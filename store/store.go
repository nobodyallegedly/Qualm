// Package store is a thin key-value layer over bbolt.
package store

import (
	"encoding/binary"
	"encoding/json"
	"errors"

	bolt "go.etcd.io/bbolt"
)

// ErrNotFound is returned when a key is absent.
var ErrNotFound = errors.New("not found")

// DB is a bbolt database with JSON values.
type DB struct{ b *bolt.DB }

// Open opens or creates a database file. An empty path opens nothing and
// every write is discarded, which is what tests want.
func Open(path string) (*DB, error) {
	if path == "" {
		return &DB{}, nil
	}
	b, err := bolt.Open(path, 0o600, nil)
	if err != nil {
		return nil, err
	}
	return &DB{b}, nil
}

func (d *DB) Close() error {
	if d.b == nil {
		return nil
	}
	return d.b.Close()
}

// Put stores v as JSON under bucket/key.
func (d *DB) Put(bucket string, key []byte, v any) error {
	if d.b == nil {
		return nil
	}
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return d.b.Update(func(tx *bolt.Tx) error {
		bk, err := tx.CreateBucketIfNotExists([]byte(bucket))
		if err != nil {
			return err
		}
		return bk.Put(key, data)
	})
}

// Get loads bucket/key into v.
func (d *DB) Get(bucket string, key []byte, v any) error {
	if d.b == nil {
		return ErrNotFound
	}
	var data []byte
	err := d.b.View(func(tx *bolt.Tx) error {
		bk := tx.Bucket([]byte(bucket))
		if bk == nil {
			return ErrNotFound
		}
		got := bk.Get(key)
		if got == nil {
			return ErrNotFound
		}
		data = append([]byte(nil), got...)
		return nil
	})
	if err != nil {
		return err
	}
	return json.Unmarshal(data, v)
}

// Each calls fn for every value in bucket in key order until fn returns false.
func (d *DB) Each(bucket string, fn func(key, value []byte) bool) error {
	if d.b == nil {
		return nil
	}
	return d.b.View(func(tx *bolt.Tx) error {
		bk := tx.Bucket([]byte(bucket))
		if bk == nil {
			return nil
		}
		c := bk.Cursor()
		for k, v := c.First(); k != nil; k, v = c.Next() {
			if !fn(k, v) {
				return nil
			}
		}
		return nil
	})
}

// HeightKey is a big-endian height, so keys sort by height.
func HeightKey(h int64) []byte { return binary.BigEndian.AppendUint64(nil, uint64(h)) }
