package teams

import (
	"encoding/json"
	"fmt"
	"hash/fnv"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
)

// The chat engine names a person by an int64. Teams names a person by their Microsoft Entra object ID, a GUID, which
// does not fit one: the number is taken from the GUID's hash, and the GUID is kept beside it to show back.

var guidRe = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// UserNumber is the engine's number for a person's object ID.
func UserNumber(aad string) (int64, bool) {
	aad = strings.ToLower(strings.TrimSpace(aad))
	if !guidRe.MatchString(aad) {
		return 0, false
	}
	h := fnv.New64a()
	h.Write([]byte(aad))
	return int64(h.Sum64()>>2) + 1, true // positive, never 0
}

// UsersFrom builds an allowlist from object IDs, as the config file or TALARIA_TEAMS_ALLOWED_USERS holds them.
func UsersFrom(ids []string) (map[int64]bool, error) {
	out := map[int64]bool{}
	for _, id := range ids {
		for _, f := range strings.FieldsFunc(id, func(r rune) bool { return r == ',' || r == ' ' || r == '\n' || r == '\t' }) {
			n, ok := UserNumber(f)
			if !ok {
				return nil, fmt.Errorf("%q is not a Microsoft Entra object ID (it looks like 1b2c3d4e-0000-1111-2222-333344445555)", f)
			}
			out[n] = true
		}
	}
	return out, nil
}

// Ref is where a person's one-to-one chat with the bot is: what a message to them is sent to.
type Ref struct {
	AAD     string `json:"aad"`
	Name    string `json:"name,omitempty"`
	Conv    string `json:"conv"`
	Service string `json:"service"`
}

// maxStrangers bounds the chats kept for people who are not on the allowlist: anyone in a tenant may write to the bot.
const maxStrangers = 1000

// refs keeps each person's chat. Those of allowed people are written down, so a scheduled message reaches them after a
// restart; a stranger's is only kept in memory, and only the latest of them.
type refs struct {
	path    string
	allowed map[int64]bool

	mu     sync.Mutex
	byUser map[int64]Ref
	order  []int64 // strangers, oldest first
}

func openRefs(path string, allowed map[int64]bool) *refs {
	r := &refs{path: path, allowed: allowed, byUser: map[int64]Ref{}}
	if raw, err := os.ReadFile(path); err == nil {
		var kept map[string]Ref
		if json.Unmarshal(raw, &kept) == nil {
			for _, ref := range kept {
				if n, ok := UserNumber(ref.AAD); ok && allowed[n] && TrustedServiceOr(ref.Service) {
					r.byUser[n] = ref
				}
			}
		}
	}
	return r
}

// TrustedServiceOr is TrustedService, which a kept address must still pass when read back.
var TrustedServiceOr = TrustedService

func (r *refs) get(user int64) (Ref, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	ref, ok := r.byUser[user]
	return ref, ok
}

func (r *refs) put(user int64, ref Ref) {
	r.mu.Lock()
	defer r.mu.Unlock()
	old, had := r.byUser[user]
	r.byUser[user] = ref
	if !r.allowed[user] {
		if !had {
			r.order = append(r.order, user)
		}
		for len(r.order) > maxStrangers {
			delete(r.byUser, r.order[0])
			r.order = r.order[1:]
		}
		return
	}
	if had && old == ref {
		return
	}
	r.saveLocked()
}

func (r *refs) saveLocked() {
	if r.path == "" {
		return
	}
	kept := map[string]Ref{}
	for n, ref := range r.byUser {
		if r.allowed[n] {
			kept[ref.AAD] = ref
		}
	}
	raw, err := json.Marshal(kept)
	if err != nil {
		return
	}
	os.MkdirAll(filepath.Dir(r.path), 0o700)
	tmp := r.path + ".tmp"
	if os.WriteFile(tmp, raw, 0o600) == nil {
		os.Rename(tmp, r.path)
	}
}
