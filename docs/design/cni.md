# pkg/cni: spec, verbs and versions

**Status:** version constants only (Milestone 0). Verbs arrive in Milestone 1.

OwlCNI targets [CNI spec 1.1.0](https://github.com/containernetworking/cni/blob/main/SPEC.md)
and also answers for 1.0.0. The verbs a 1.1.0 plugin handles:

| Verb | What the runtime asks | First milestone |
| --- | --- | --- |
| `VERSION` | Which spec versions do you support? | 1 |
| `ADD` | Connect this container's netns to the network | 1 (fixed result), 2 (real) |
| `DEL` | Undo ADD; must succeed even if things are already gone | 2 |
| `CHECK` | Is the container still set up as ADD left it? | 2 |
| `GC` | Clean up anything not in this list of valid attachments | 4 |
| `STATUS` | Is the plugin ready to accept ADD? | 4 |

## Plan

- Use `github.com/containernetworking/cni/pkg/skel` for dispatch and
  `pkg/types/100` for results, so the code reads like the reference plugins.
- Milestone 1 logs every call (env vars, stdin, result) as JSON before any
  networking exists, so learners see the raw conversation first.
