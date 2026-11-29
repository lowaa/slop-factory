-- +goose Up
-- The reviewer's usage harness is review now (go-server-kit v0.2.0's
-- llmusage.HarnessReview), and the rows already stored follow, whether they
-- carry slop-review or the self-review that came before it. The store joins a
-- transcript's tool rows to its usage rows on a key that includes harness, so
-- the rows must move before the new names are reported.
-- In a rolling upgrade a pod from before the rename still serves after this
-- runs, and keys a legacy reporter's next report apart from the moved rows,
-- counting it whole once; the new code reads either name as review
-- (internal/llmusage), so nothing after that window is counted twice.
-- llm_tool_usage references llm_usage by that key, without ON UPDATE CASCADE,
-- so the reference is dropped while both sides move and then restored (which
-- checks it again).
-- +goose StatementBegin
SELECT go_db_with_rls_lifted(
    ARRAY['llm_usage', 'llm_tool_usage', 'llm_usage_marks', 'llm_guidance_usage'],
    $body$
    ALTER TABLE llm_tool_usage DROP CONSTRAINT llm_tool_usage_tenant_id_agent_id_transcript_key_provider__fkey;
    UPDATE llm_usage SET harness = 'review' WHERE harness IN ('slop-review', 'self-review');
    UPDATE llm_tool_usage SET harness = 'review' WHERE harness IN ('slop-review', 'self-review');
    ALTER TABLE llm_tool_usage ADD CONSTRAINT llm_tool_usage_tenant_id_agent_id_transcript_key_provider__fkey
        FOREIGN KEY (tenant_id, agent_id, transcript_key, provider, model, harness, billing_mode)
        REFERENCES llm_usage (tenant_id, agent_id, transcript_key, provider, model, harness, billing_mode) ON DELETE CASCADE;
    UPDATE llm_usage_marks SET harness = 'review' WHERE harness IN ('slop-review', 'self-review');
    UPDATE llm_guidance_usage SET harness = 'review' WHERE harness IN ('slop-review', 'self-review');
    $body$);
-- +goose StatementEnd

-- +goose Down
-- Back to slop-review, the name the previous release reports and reads.
-- Which rows were self-review before 000175 is not kept, as 000175's own Up
-- did not keep it either.
-- +goose StatementBegin
SELECT go_db_with_rls_lifted(
    ARRAY['llm_usage', 'llm_tool_usage', 'llm_usage_marks', 'llm_guidance_usage'],
    $body$
    ALTER TABLE llm_tool_usage DROP CONSTRAINT llm_tool_usage_tenant_id_agent_id_transcript_key_provider__fkey;
    UPDATE llm_usage SET harness = 'slop-review' WHERE harness = 'review';
    UPDATE llm_tool_usage SET harness = 'slop-review' WHERE harness = 'review';
    ALTER TABLE llm_tool_usage ADD CONSTRAINT llm_tool_usage_tenant_id_agent_id_transcript_key_provider__fkey
        FOREIGN KEY (tenant_id, agent_id, transcript_key, provider, model, harness, billing_mode)
        REFERENCES llm_usage (tenant_id, agent_id, transcript_key, provider, model, harness, billing_mode) ON DELETE CASCADE;
    UPDATE llm_usage_marks SET harness = 'slop-review' WHERE harness = 'review';
    UPDATE llm_guidance_usage SET harness = 'slop-review' WHERE harness = 'review';
    $body$);
-- +goose StatementEnd
