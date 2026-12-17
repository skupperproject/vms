/*
Licensed to the Apache Software Foundation (ASF) under one
or more contributor license agreements.  See the NOTICE file
distributed with this work for additional information
regarding copyright ownership.  The ASF licenses this file
to you under the Apache License, Version 2.0 (the
"License"); you may not use this file except in compliance
with the License.  You may obtain a copy of the License at

  http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing,
software distributed under the License is distributed on an
"AS IS" BASIS, WITHOUT WARRANTIES OR CONDITIONS OF ANY
KIND, either express or implied.  See the License for the
specific language governing permissions and limitations
under the License.
*/

package diff

import (
	"bytes"
	"sort"
)

// FileChange represents an added or updated file path and its desired bytes.
type FileChange struct {
	Path    string
	Content []byte
}

// ChangeSet holds the deterministic set of file mutations between current and desired state.
type ChangeSet struct {
	Added   []FileChange
	Updated []FileChange
	Deleted []string
}

// IsEmpty reports whether there are no file additions, updates, or deletions.
func (c ChangeSet) IsEmpty() bool {
	return len(c.Added) == 0 && len(c.Updated) == 0 && len(c.Deleted) == 0
}

// Compute compares current and desired path-to-content maps and returns a sorted ChangeSet.
func Compute(current, desired map[string][]byte) ChangeSet {
	var cs ChangeSet

	for p, desiredBytes := range desired {
		currentBytes, exists := current[p]
		if !exists {
			cs.Added = append(cs.Added, FileChange{
				Path:    p,
				Content: append([]byte(nil), desiredBytes...),
			})
			continue
		}
		if !bytes.Equal(currentBytes, desiredBytes) {
			cs.Updated = append(cs.Updated, FileChange{
				Path:    p,
				Content: append([]byte(nil), desiredBytes...),
			})
		}
	}

	for p := range current {
		if _, exists := desired[p]; !exists {
			cs.Deleted = append(cs.Deleted, p)
		}
	}

	sort.Slice(cs.Added, func(i, j int) bool { return cs.Added[i].Path < cs.Added[j].Path })
	sort.Slice(cs.Updated, func(i, j int) bool { return cs.Updated[i].Path < cs.Updated[j].Path })
	sort.Strings(cs.Deleted)

	return cs
}
