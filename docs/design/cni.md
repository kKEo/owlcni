# pkg/cni: spec, verbs and versions

**Status:** all verbs answered, `ADD` with a fixed result, every call logged (Milestone 1). Real `ADD`, `DEL` and `CHECK` arrive in Milestone 2.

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

## As built (Milestone 1)

- Names: config file `10-owlcni.conflist`, network name `owlcni`, plugin
  `type: owlcni` (`pkg/cni/plugin.go`, `lab/10-owlcni.conflist`).
- `cni.Run` reads stdin, lets `skel.PluginMainFuncsWithError` work against
  pipes and then prints and logs what skel wrote. skel itself answers `VERSION`
  and rejects unknown spec versions (error code 1).
- Call log: one JSON line per call in `/var/log/owlcni/calls.jsonl`. The path
  comes from the `OWLCNI_CALL_LOG` environment variable, else the `logFile`
  config key, else the default. A log that cannot be written never fails the
  call.
- The fixed `ADD` result names `CNI_IFNAME` in `CNI_NETNS` and the address
  `192.0.2.2/24` (a documentation range), and is converted to the `cniVersion`
  on input.
- Errors are CNI error JSON on stdout: code 6 for config that is not JSON,
  code 7 for a config that cannot be used.
