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

import "testing"

func TestCompute(t *testing.T) {
	current := map[string][]byte{
		"keep.yaml":   []byte("same"),
		"update.yaml": []byte("old"),
		"remove.yaml": []byte("gone"),
	}
	desired := map[string][]byte{
		"keep.yaml":   []byte("same"),
		"update.yaml": []byte("new"),
		"add-b.yaml":  []byte("b"),
		"add-a.yaml":  []byte("a"),
	}

	cs := Compute(current, desired)
	if cs.IsEmpty() {
		t.Fatalf("expected non-empty ChangeSet")
	}
	if len(cs.Added) != 2 || cs.Added[0].Path != "add-a.yaml" || cs.Added[1].Path != "add-b.yaml" {
		t.Errorf("unexpected Added: %+v", cs.Added)
	}
	if len(cs.Updated) != 1 || cs.Updated[0].Path != "update.yaml" || string(cs.Updated[0].Content) != "new" {
		t.Errorf("unexpected Updated: %+v", cs.Updated)
	}
	if len(cs.Deleted) != 1 || cs.Deleted[0] != "remove.yaml" {
		t.Errorf("unexpected Deleted: %+v", cs.Deleted)
	}
}

func TestCompute_NoChanges(t *testing.T) {
	files := map[string][]byte{"a.yaml": []byte("content")}
	cs := Compute(files, map[string][]byte{"a.yaml": []byte("content")})
	if !cs.IsEmpty() {
		t.Fatalf("expected empty ChangeSet, got %+v", cs)
	}
}
