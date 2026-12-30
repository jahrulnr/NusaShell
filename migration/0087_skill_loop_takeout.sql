-- The skill review pass and skill builder are gone (#512): no code path can
-- start a skill model call, and the learned root is an ordinary skill root
-- the agents write with their own file tools. These tables held the loop's
-- state — proposals, ownership, review cadence, per-room iterations, and
-- build outcomes — and nothing reads them any more.
DROP TABLE skill_proposals;
DROP TABLE skill_ownership;
DROP TABLE skill_review_state;
DROP TABLE skill_review_room_iterations;
DROP TABLE skill_build_outcomes;
