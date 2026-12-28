# SOP and checklists

An SOP works when someone new follows it alone and gets the same result.

## Gather

Get the real procedure, not the ideal one: ask the person who does it or watch it
done. **Never run a real procedure just to document it:** use a test environment, or read
the steps against screenshots and logs. Anything that pays, sends, deletes, or changes
access needs the owner's yes first. Ask where it goes wrong, what they check without mentioning, and what they do when
the usual person is away. Mark any step you have not seen performed.

## Shape

```markdown
# <Verb + object>: e.g. "Refund a customer payment"
Owner · Version · Effective date · Next review

**Purpose:** one sentence
**When:** the trigger, and when not to use this
**Who:** the role that does it, the role that approves it
**Before you start:** access, tools, documents, time needed

## Steps
1. <One action>. → <What you should see>

## If something goes wrong
| You see | Do | Tell |

## Records
What is saved, where, and for how long
```

- One action per step, starting with a verb. State the expected result wherever a mistake
  is possible.
- Exact names of buttons, files, and menus, with a value from a real example.
- Put a warning **before** the step it protects, never after.
- Write a decision as "If A, go to step 5. If B, stop and call the supervisor." With more
  than three branches, draw a flowchart.
- Name roles, not people; keep contact details in one place that is easy to update.
- Never put a password in an SOP; say where access is requested.

A checklist is for someone who knows the job: under ten items, each verifiable, only what
gets forgotten or is dangerous to miss.

## Prove it

Have someone who has not done the task follow it without help, or walk through it in a
test environment. Every question they ask is a missing line. If nobody has tried it, label it a draft.
