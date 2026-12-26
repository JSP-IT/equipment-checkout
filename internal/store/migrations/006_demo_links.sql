-- Which example problem report a link of the suite's example data belongs to (PUT /api/suite/demo/links). Reports that
-- people make on example items are example rows too, so demo = 1 alone does not tell. A report that came from another
-- app always has a link; the added example reports have none.
ALTER TABLE equipment_problems ADD COLUMN demo_key TEXT NOT NULL DEFAULT '';

UPDATE equipment_problems SET demo_key = 'handover-evening'
WHERE demo = 1 AND source_app = 'handover-log' AND source_url = '' AND kind = 'broken';
