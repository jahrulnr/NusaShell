-- Marks messages this device sent, distinguishing them from messages the owner typed on another device of the same account.
ALTER TABLE chat_messages ADD COLUMN sent_here INTEGER NOT NULL DEFAULT 0;
