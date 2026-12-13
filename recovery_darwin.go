package main

// macOS has no implemented native identity provider yet. A stale marker
// remains blocked until the operator verifies all related processes stopped.
func inspectProcess(pid int) (processEvidence,string) {
	return processEvidence{},"unknown"
}
