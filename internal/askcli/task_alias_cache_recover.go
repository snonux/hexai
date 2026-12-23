package askcli

import (
	"fmt"
	"os"
	"regexp"
	"strconv"
)

// corruptTaskAliasCacheSuffix names the copy kept of an unparsable cache.
const corruptTaskAliasCacheSuffix = ".corrupt"

var (
	corruptNextIDPattern = regexp.MustCompile(`"next_id"\s*:\s*(\d+)`)
	corruptAliasPattern  = regexp.MustCompile(`"alias"\s*:\s*"([0-9a-z]+)"`)
)

// recoverCorruptTaskAliasCache moves an unparsable cache file aside and
// returns an empty cache whose NextID lies above every ID the damaged data
// still mentions. Deleting the file and restarting at 0 would hand aliases
// that agents may still have in their notes to different tasks. The returned
// cache is marked repaired so the caller writes a valid file right away.
func recoverCorruptTaskAliasCache(path string, data []byte) taskAliasCache {
	if err := os.Rename(path, path+corruptTaskAliasCacheSuffix); err != nil {
		_, _ = fmt.Fprintf(os.Stderr, "ask: could not move corrupt alias cache aside: %v\n", err)
	}
	return taskAliasCache{NextID: recoverTaskAliasNextID(data), repaired: true}
}

// recoverTaskAliasNextID scans damaged cache JSON for the next_id counter and
// alias values and returns one past the highest ID found (0 when none).
func recoverTaskAliasNextID(data []byte) uint64 {
	var next uint64
	for _, m := range corruptNextIDPattern.FindAllSubmatch(data, -1) {
		if id, err := strconv.ParseUint(string(m[1]), 10, 64); err == nil && id > next {
			next = id
		}
	}
	for _, m := range corruptAliasPattern.FindAllSubmatch(data, -1) {
		if id, ok := decodeTaskAliasID(string(m[1])); ok && id+1 > next {
			next = id + 1
		}
	}
	return next
}
