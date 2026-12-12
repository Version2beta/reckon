# Validate what the received evidence supports

A schema-valid answer with a valid citation can still omit a condition or an
exception that was present in the supplied evidence. Citation membership,
claim support, and task coverage are separate checks.

The application owns an immutable index of the exact selected representation and
received spans: content digest, view, offsets, and current or historical standing.
Bind that index to the invocation locally. Reckon can return a typed result and
allowed execution correlators; `cleanroom.Infer` checks that cited IDs were
selected, not that the cited text supports a claim. Before a result reaches a
consumer that can act on it, the application should resolve the references in the
invocation's view, test claim support (including permission, conditions, and
negation), and check that every required proposition was addressed. Avoid storing
payloads in telemetry just to make the join.

Keep outcomes distinct: **reference invalid**, **unsupported claim**,
**exposed clause omitted**, and **insufficient exposure**. A correct route or URL
is not claim support. Permission to request a reservation is not confirmation;
words from a representation the model did not receive cannot fill a gap.

A small fixed-output Go consumer fixture could distinguish a valid ID pointing to
an insufficient span, a visible condition omitted from an otherwise correct
answer, and a supported answer without invented confirmation. These are example
controls, not executed acceptance cases. Keep the protected path fresh-only. If
reuse is separately introduced later, test stale or withdrawn evidence and check
current authorization and standing before supplying an exact reconstructed view.
