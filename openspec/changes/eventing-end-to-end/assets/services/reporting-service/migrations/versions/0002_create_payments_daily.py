"""Create payments_daily: payments per user, UTC day and outcome, built from payment events.

Revision ID: 0002
Revises: 0001
"""

from collections.abc import Sequence

import sqlalchemy as sa
from alembic import op

revision: str = "0002"
down_revision: str | None = "0001"
branch_labels: str | Sequence[str] | None = None
depends_on: str | Sequence[str] | None = None


def upgrade() -> None:
    op.create_table(
        "payments_daily",
        sa.Column("user_id", sa.Uuid(), nullable=False),
        sa.Column("day", sa.Date(), nullable=False),
        sa.Column("outcome", sa.Text(), nullable=False),
        sa.Column("payments", sa.Integer(), nullable=False),
        sa.PrimaryKeyConstraint("user_id", "day", "outcome"),
        sa.CheckConstraint("outcome in ('succeeded', 'failed')", name="payments_daily_outcome_check"),
        sa.CheckConstraint("payments > 0", name="payments_daily_payments_check"),
        schema="reporting",
    )


def downgrade() -> None:
    op.drop_table("payments_daily", schema="reporting")
