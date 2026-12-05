package agentproto

// KindDisk (host → guest) asks how full the sandbox's disks are: no request line, and the
// guest replies with a []Disk line, or an Error. A guest older than v0.10.1 replies with
// an Error, and one older than v0.34.0 leaves out the root disk and Used.
const KindDisk = "disk"

// Disk names.
const (
	DiskHome      = "home"      // the terminal user's home: harness state, caches, snapshots
	DiskWorkspace = "workspace" // /workspace
	DiskDocker    = "docker"    // /var/lib/docker: images, containers, volumes, build cache
	DiskRoot      = "root"      // /: the image's layers under what the sandbox wrote, such as apt's packages
)

// DockerDir is where the Docker disk is mounted.
const DockerDir = "/var/lib/docker"

// With TransferURLEnv set, `studio-agent <tree>-export` POSTs its archive there instead of
// writing it to stdout, trusting the CA certificate in TransferCAEnv.
const (
	TransferURLEnv = "STUDIO_TRANSFER_URL"
	TransferCAEnv  = "STUDIO_TRANSFER_CA"
)

// A rebase that keeps tools asks the new VM what it already has with `studio-agent tools-have`,
// which prints one name relative to /opt/mise per line: each installs/<tool>/<version> and each
// plugins/<name>. It passes them, one per line, to the old VM's `tools-export` in ToolsHaveEnv,
// and the export leaves them out: the import would keep the new VM's own anyway.
const (
	ToolsHaveEnv = "STUDIO_TOOLS_HAVE"
	// MaxToolsHave bounds ToolsHaveEnv; a longer list is not passed, and everything is copied.
	MaxToolsHave = 64 << 10
)

// Disk is one of the sandbox's disks, in bytes, as the one writing to it sees it: for the
// home, workspace and root disks, the terminal user, so Free leaves out what only root may
// use; for Docker's disk, root, as its daemon is. Used counts what is written whoever sees
// it, so Used and Free add up to less than Total by the blocks ext4 keeps for root.
type Disk struct {
	Name  string `json:"name" enum:"root,home,workspace,docker"`
	Used  int64  `json:"used,omitempty" doc:"Bytes in use; absent from a guest older than v0.34.0"`
	Free  int64  `json:"free"`
	Total int64  `json:"total"`
}

// InUse is Used, or for a guest that leaves it out, what isn't free.
func (d Disk) InUse() int64 {
	if d.Used > 0 {
		return d.Used
	}
	return max(d.Total-d.Free, 0)
}

// Low says the disk is nearly full: under a tenth of it, up to 512 MiB, is free. Agents
// write their sessions to the home disk, and stop when it fills.
func (d Disk) Low() bool { return d.Total > 0 && d.Free < min(d.Total/10, 512<<20) }

// Full says too little is free for an agent to write its session: under 64 MiB, or a
// fiftieth of a smaller disk.
func (d Disk) Full() bool { return d.Total > 0 && d.Free < min(d.Total/50, 64<<20) }

// A copy between VMs tells how far it got. A zstd export (`<tree>-export --zstd`) first counts
// the bytes of the tree's files and writes them in the PAX record ArchiveSizeRecord of a global
// header at the start of its archive. `<tree>-import` writes a CopyProgressPrefix line to its
// stdout about once a second while it runs, and once at the end: "copied <bytes> <total>", the
// bytes of files written so far and the archive's total, 0 when the archive doesn't say.
const (
	ArchiveSizeRecord  = "STUDIO.size"
	CopyProgressPrefix = "copied "
)
