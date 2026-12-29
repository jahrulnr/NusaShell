package system

// WorkloadCoreCgroup is the child of the base cgroup NusaShell moves its
// own processes into: cgroup v2 refuses to hand a controller to a cgroup
// that has processes of its own, so the base must be emptied before its
// subtree_control takes cpu and memory. The own-cgroup backend and the
// OpenRC service script both name it, which is why the name lives in a
// file every platform compiles.
const WorkloadCoreCgroup = "nusashellcore"
