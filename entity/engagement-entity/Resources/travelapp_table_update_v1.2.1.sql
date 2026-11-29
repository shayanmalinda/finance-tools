-- v1.2.1: several holders per budget line, stored as work emails.
-- For databases that already ran the old v1.2.0 (staging). The old holder_name and
-- holder_email columns of budget_line stay in place; the code no longer reads or writes them.
CREATE TABLE IF NOT EXISTS travelapp.budget_line_holder (
  line_id INT UNSIGNED NOT NULL,
  email VARCHAR(255) NOT NULL,
  PRIMARY KEY (line_id, email)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4;
