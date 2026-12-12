// Package ctl is the owlctl program: it asks the agents what OwlCNI built
// and prints the answer for people.
//
// owlctl runs on a laptop. It finds the node of a pod through the Kubernetes
// API and reads that node's agent through the API server's node proxy
// (internal/api lists the endpoints), so it needs a kubeconfig and nothing
// else: no SSH, no exec into a node.
//
// Design note: docs/design/architecture.md
package ctl
