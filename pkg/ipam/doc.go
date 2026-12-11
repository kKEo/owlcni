// Package ipam allocates pod IP addresses.
//
// ipam.go defines the Allocator interface and file.go the allocator OwlCNI
// uses: one JSON file per lease under /var/lib/owlcni/ipam, so a learner can
// `ls` the pool and `cat` a lease. OwlCNI does not delegate to the reference
// host-local plugin, because writing the allocator is the lesson.
//
// Design note: docs/design/ipam.md
package ipam
