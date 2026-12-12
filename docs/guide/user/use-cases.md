# Use cases

Four situations OwlCNI was built for. They describe kinds of readers, not named customers.

## You use Kubernetes and the network is a black box

**The problem.** Your pods get addresses and reach each other, and you have never seen how.
When something breaks, words such as "veth", "bridge" and "CNI" appear in error messages
and mean nothing to you.

**How OwlCNI helps.** It connects a pod in nine named steps and shows you each one with
the state before and after.

**What you do.** Follow the [quick start](quick-start.md), then read
[How it works](how-it-works.md) with `owlctl explain` open next to it.

## You learn best by breaking things

**The problem.** Explanations only stick once you have seen the failure they prevent, and
you cannot break the network of a cluster other people use.

**How OwlCNI helps.** The practice cluster is yours alone and is recreated in a minute.
OwlCNI has a switch that makes any one step fail, and every lab guide ends with something
to break and the explanation of what you then see.

**What you do.** Work through the [lab guides](https://github.com/kKEo/owlcni/blob/master/lab/guides/README.md) in order.

## You teach or run a workshop

**The problem.** You need a network plugin that a group can install in minutes, that
behaves the same on every laptop, and whose inner workings fit on a slide.

**How OwlCNI helps.** One command creates the cluster, one installs OwlCNI, and
`make demo` tells the whole story in about five minutes with pauses between chapters.
The commands in the guides are run automatically by the project's own checks, so they
stay correct.

**What you do.** Run `make demo` once yourself, then pick the guides that match your
session.

## You want to write a network plugin yourself

**The problem.** The CNI specification says what a plugin must answer, not how to build
one, and production plugins are too large to read in an evening.

**How OwlCNI helps.** It is a complete, small plugin whose parts are separate and each
described in a short design note. It also records the exact conversation between
Kubernetes and the plugin, so you can read what a plugin is really asked.

**What you do.** Read [lab guide 1](https://github.com/kKEo/owlcni/blob/master/lab/guides/01-hello-cni.md), then the
[design notes](https://github.com/kKEo/owlcni/blob/master/docs/design/README.md).
