# Schemas of the JSP-IT interoperability standard

Copies of the shared JSON Schemas (2020-12) of the
[JSP-IT application interoperability standard](https://github.com/JSP-IT-Solutions-Group/.github/blob/main/docs/interoperability/README.md),
version 1.0.0, from its `docs/interoperability/schemas/` folder. They are copied unchanged, so that the tests run
without a network:

| File | Content | Used by |
| --- | --- | --- |
| [`event.schema.json`](event.schema.json) | The event envelope (CloudEvents 1.0, JSON structured mode) | `internal/webhooks/schema_test.go`: every event the register sends is valid against it; `internal/web/openapi_test.go`: so are the event examples of the OpenAPI document |
| [`common.schema.json`](common.schema.json) | Shared identifier formats, referenced by `event.schema.json` | as above |
| [`error.schema.json`](error.schema.json) | The error answer | `internal/web/api_test.go`: every error answer of `/api/v1` in the tests is valid against it; `internal/web/openapi_test.go`: so are the error examples of the OpenAPI document |

The standard's webhook signature test vectors are copied in the same way to
[`internal/webhooks/testdata/webhook-signatures.json`](../../../internal/webhooks/testdata/webhook-signatures.json),
and its vacuum ruleset to [`api/vacuum-ruleset.yaml`](../../../api/vacuum-ruleset.yaml), which CI uses to lint
[`api/openapi.json`](../../../api/openapi.json).

When the standard changes, copy the files again from its repository and run the tests. The register's own event
schemas, one per event type, are in [`docs/events`](..).
