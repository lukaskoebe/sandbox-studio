// Package childproc runs helper processes of Studio's own binary (a hidden command) that end
// with Studio: a watch's jq condition (internal/mcp) and the embedding model
// (internal/memory). Their work could end the process it runs in, by memory or a native
// fault, so it runs in one of its own.
//
// Self is the binary to start. Tie, before Start, and Contain, after it, make the child end
// when Studio does: on Linux the kernel sends it SIGKILL when the thread that started it ends
// (Pdeathsig), on Windows it runs in a job object that ends it when Studio's handle closes,
// also when Studio crashes. On macOS there is neither; a child that reads its stdin until
// end of file ends when Studio does too, as the pipe closes then on every system.
package childproc
