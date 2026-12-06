---
title: 1. Record architecture decisions
description: >-
  Architecturally significant decisions are recorded as ADRs in this directory,
  following the Nygard format with a YAML frontmatter block that makes each record
  discoverable by tooling and coding agents. New decisions are recorded here rather
  than as OpenSpec changes.
status: accepted
date: 2026-12-06
---

# 1. Record architecture decisions

Date: 2026-12-06

## Status

Accepted

## Context

We need to record the architectural decisions made on this project.

Until now, design decisions were reviewed as OpenSpec changes under `openspec/`, which
pair a proposal and a design with behaviour specifications and a task list. That format
records what the system must do as well as why, and each change has to be archived into
the specifications once it ships. The reasoning behind a decision is spread across
several files, and the task list goes stale as soon as the work is done.

## Decision

We will use Architecture Decision Records, as
[described by Michael Nygard](https://cognitect.com/blog/2011/11/15/documenting-architecture-decisions),
in `docs/adr/`. Each record starts with a YAML frontmatter block holding its title,
a short description, its status and its date.

New decisions are recorded as ADRs. The existing OpenSpec specifications and archived
changes stay as the history of the decisions made before this one.

## Consequences

The reasoning behind each decision lives in one short file that stays true after the
work ships. Tasks and procedures move to issues, pull requests and how-to documents.

Behaviour that OpenSpec captured as scenarios is no longer written down in that form
for new work. The integration and unit tests carry it instead, and the guarantees a
user relies on are stated in the README and in the ADR that decided them.

See Michael Nygard's article, linked above. For a lightweight ADR toolset, see Nat
Pryce's [adr-tools](https://github.com/npryce/adr-tools).
