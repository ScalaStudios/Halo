create table push_registrations (
  id text primary key,
  user_id text not null references users (id) on delete cascade,
  session_id text not null references sessions (id) on delete cascade,
  handle text not null,
  secret_sealed bytea not null,
  created_at timestamptz not null default now(),
  unique (session_id, handle)
);

create index push_registrations_user on push_registrations (user_id);

alter table webhook_deliveries
  add column push_registration_id text references push_registrations (id) on delete cascade,
  drop constraint webhook_deliveries_target,
  add constraint webhook_deliveries_target check (num_nonnulls(endpoint_id, rule_id, app_id, push_registration_id) = 1);

create index webhook_deliveries_push on webhook_deliveries (push_registration_id, created_at) where push_registration_id is not null;
