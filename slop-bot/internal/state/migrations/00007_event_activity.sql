-- +goose Up

-- `status` shows when each agent last did anything, and its last tool, so a
-- silent agent is visibly silent. These find an agent's newest
-- conversation event and its newest tool start without reading the rest of
-- its history. They are partial, so the events slop-bot logs itself cost
-- them nothing.
CREATE INDEX events_agent_harness ON events (agent_id, seq) WHERE type LIKE 'harness.%';
CREATE INDEX events_agent_tool ON events (agent_id, seq) WHERE type = 'harness.tool_started';

-- +goose Down

DROP INDEX events_agent_tool;
DROP INDEX events_agent_harness;
