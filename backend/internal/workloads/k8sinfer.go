package workloads

import (
	"fmt"
	"regexp"
	"strings"
)

// dns1123 limits what may reach a kubectl hint. Hints are shown to a human to
// copy and run, and the pod and workload names come from query parameters, so
// anything that is not a plain DNS-1123 label is dropped rather than quoted.
var dns1123 = regexp.MustCompile(`^[a-z0-9]([-a-z0-9.]{0,251}[a-z0-9])?$`)

// Hint is one copyable kubectl command.
type Hint struct {
	Label   string `json:"label"`
	Command string `json:"command"`
}

// KubectlHints returns the commands the UI offers for a Kubernetes scope,
// following the plan's section A table. Kubernetes-owned workloads are not
// mutated by conman, so the operator gets a command rather than a button:
// rollout restart and scale are kubelet/controller operations, and pod delete
// is a kubelet re-create. Non-Kubernetes scope keys get no hints.
func KubectlHints(scopeKey, pod, workload, workloadKind string) []Hint {
	hints := []Hint{}
	parts := strings.Split(scopeKey, "/")
	if len(parts) != 3 || parts[0] != KindK8s {
		return hints
	}
	ns := parts[2]
	if !dns1123.MatchString(ns) {
		return hints
	}

	hints = append(hints,
		Hint{Label: "List pods", Command: fmt.Sprintf("kubectl get pods -n %s -o wide", ns)},
		Hint{Label: "Namespace events", Command: fmt.Sprintf("kubectl get events -n %s --sort-by=.lastTimestamp", ns)},
	)

	if dns1123.MatchString(pod) {
		hints = append(hints,
			Hint{Label: "Describe pod", Command: fmt.Sprintf("kubectl describe pod %s -n %s", pod, ns)},
			Hint{Label: "Pod logs (all containers)", Command: fmt.Sprintf("kubectl logs %s -n %s --all-containers --timestamps", pod, ns)},
			Hint{Label: "Delete pod (the controller re-creates it)", Command: fmt.Sprintf("kubectl delete pod %s -n %s", pod, ns)},
		)
	}

	if dns1123.MatchString(workload) {
		var res string
		switch workloadKind {
		case WorkloadDeployment:
			res = "deployment"
		case WorkloadStatefulSet:
			res = "statefulset"
		case WorkloadDaemonSet:
			res = "daemonset"
		case WorkloadJob:
			hints = append(hints, Hint{Label: "Job status", Command: fmt.Sprintf("kubectl describe job %s -n %s", workload, ns)})
		}
		if res != "" {
			ref := res + "/" + workload
			hints = append(hints,
				Hint{Label: "Restart rollout", Command: fmt.Sprintf("kubectl rollout restart %s -n %s", ref, ns)},
				Hint{Label: "Rollout status", Command: fmt.Sprintf("kubectl rollout status %s -n %s", ref, ns)},
			)
			if res != "daemonset" {
				hints = append(hints, Hint{Label: "Scale replicas", Command: fmt.Sprintf("kubectl scale %s --replicas=<n> -n %s", ref, ns)})
			}
		}
	}
	return hints
}
