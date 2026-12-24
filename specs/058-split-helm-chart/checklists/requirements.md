# Specification Quality Checklist: Split the Helm chart

**Purpose**: Validate specification completeness and quality before proceeding to planning
**Created**: 2026-12-24
**Feature**: [spec.md](../spec.md)

## Content Quality

- [x] No implementation details (languages, frameworks, APIs)
- [x] Focused on user value and business needs
- [x] Written for non-technical stakeholders
- [x] All mandatory sections completed

## Requirement Completeness

- [ ] No [NEEDS CLARIFICATION] markers remain
- [x] Requirements are testable and unambiguous
- [x] Success criteria are measurable
- [x] Success criteria are technology-agnostic (no implementation details)
- [x] All acceptance scenarios are defined
- [x] Edge cases are identified
- [x] Scope is clearly bounded
- [x] Dependencies and assumptions identified

## Feature Readiness

- [x] All functional requirements have clear acceptance criteria
- [x] User scenarios cover primary flows
- [x] Feature meets measurable outcomes defined in Success Criteria
- [x] No implementation details leak into specification

## Notes

- The spec carries no inline [NEEDS CLARIFICATION] marker, but two decisions are open in `OPEN-DECISIONS.md` (OD-3 one command or several, OD-4 the upgrade). FR-013 and FR-014 point at them. OD-1 (scope) and OD-2 (the bundled PostgreSQL) follow the maintainer's answers of 2026-12-24 (FR-001, FR-001a, FR-005). The first item stays unticked until the maintainer answers each on its decision card.
- Helm, charts, `helm install`, k3s, Argo CD, Flux and the 262,144-byte limit are named because the request is about them and admins type them. They are the product's subject, not implementation choices.
- The "State today" table cites settings and measured sizes so that the plan starts from verified facts. The sizes were measured by packaging the chart with and without each feature's files on master `4d4ef80`; they are estimates within a few hundred bytes.
- FR-007 and FR-008 (the panel finds add-ons without a setting in the main install) are the spec's own reading of the request and are listed under Assumptions.
