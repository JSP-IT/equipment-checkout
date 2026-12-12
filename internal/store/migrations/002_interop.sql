-- Version 0.2.0: the JSP-IT interoperability standard 1.0.0.

-- The checkout event's action is written with a hyphen, as the standard's event types require:
-- loan.checked_out becomes loan.checked-out. Endpoints that chose the old type get the new one.
UPDATE webhook_endpoints
SET events = TRIM(REPLACE(' ' || events || ' ', ' fi.jsp-it.equipment-checkout.loan.checked_out.v1 ',
                                               ' fi.jsp-it.equipment-checkout.loan.checked-out.v1 '))
WHERE ' ' || events || ' ' LIKE '% fi.jsp-it.equipment-checkout.loan.checked_out.v1 %';

-- The ETag of an answer to an API write with an Idempotency-Key, sent again with the replayed answer.
ALTER TABLE idempotency_keys ADD COLUMN etag TEXT NOT NULL DEFAULT '';
