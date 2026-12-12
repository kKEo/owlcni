# Welcome

**OwlCNI is a small pod network for Kubernetes that shows you every step it takes, so you can learn how pods get connected by watching it happen.**

Every Kubernetes cluster needs a network plugin: the piece that gives each pod an address and
connects it to the other pods. Most plugins are built to be fast and to stay out of sight.
OwlCNI is built the other way round. It is slow to explain itself on purpose: each thing it
does on a machine is written down, can be traced back to the pod that caused it, and can be
shown to you in plain words.

You run it on your own computer, in a practice cluster that takes one command to create and
one to delete. Nothing you do there can harm a real system.

This guide is for anyone who wants to understand how pods in Kubernetes reach each other. It
assumes you can open a terminal and run a command, and that you have heard of pods and
nodes. It does not assume that you know anything about networking.

| If you want to… | Read |
|---|---|
| Get it running and see your first pod explained | [Quick start](quick-start.md) |
| Understand the parts and how they fit together | [How it works](how-it-works.md) |
| Do a common task, such as watching a pod being connected | [Everyday use](everyday-use.md) |
| Know what OwlCNI touches on your computer | [Trust and privacy](trust.md) |
| See whether it fits what you want to learn | [Use cases](use-cases.md) |
| Fix a problem | [Questions and troubleshooting](faq.md) |
| Look up a word | [Glossary](glossary.md) |

> **Note.** OwlCNI is for learning. It is not meant to carry the traffic of a real
> cluster; [Trust and privacy](trust.md) says why.

When you are ready to go deeper, the repository has seven hands-on
[lab guides](https://github.com/kKEo/owlcni/blob/master/lab/guides/README.md), each with things to break on purpose, and one
[design note](https://github.com/kKEo/owlcni/blob/master/docs/design/README.md) per part of the program.
