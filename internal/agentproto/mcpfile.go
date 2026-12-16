package agentproto

import "path"

// KindMCPFile (host → guest, broker VMs) writes a file for an MCP server's tools into
// MCPFilesDir, as a KindUpload stream does into the workspace: UploadRequest.Dir is the one
// folder in it the file goes to, named by the content's hash, so the same file is written once.
// The guest first removes the folders of copies older than MCPFileAge, and the oldest ones past
// MaxMCPFiles.
const KindMCPFile = "mcp-file"

// MCPFilesDir is the folder of those files in a broker VM, on its workspace disk: they are there
// after the VM stopped, as when the user allows a call a day later.
var MCPFilesDir = path.Join("/workspace", "files")

// Bounds of the files an MCP server's VM keeps.
const (
	MaxMCPFile  = 25 << 20
	MaxMCPFiles = 500 << 20
	MCPFileDays = 7
)
