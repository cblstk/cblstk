package runner

// minJVMOverheadMB is the least memory a server gets on top of its heap.
const minJVMOverheadMB = 512

// CgroupLimitMB is the memory limit for a server whose java heap (-Xmx) is
// heapMB: the heap, plus a quarter of it, at least 512 MiB, for what the JVM
// uses besides the heap (metaspace, thread stacks, the JIT, direct buffers).
// A runner that can limit memory, like the systemd runner, sets this as the
// hard limit.
func CgroupLimitMB(heapMB int) int {
	return heapMB + max(minJVMOverheadMB, heapMB/4)
}
