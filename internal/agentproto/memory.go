package agentproto

// KindFreeMemory (host → guest) asks the guest to give the host the memory it only caches files
// with: no request line, and the guest replies with a FreedMemory line, or an Error. The host
// gets the pages over the following minute. A guest older than v0.63.0 replies with an Error.
const KindFreeMemory = "free-memory"

// FreedMemory is how much of the guest's memory cached files before and after, in bytes.
type FreedMemory struct {
	Before uint64 `json:"before"`
	After  uint64 `json:"after"`
}
