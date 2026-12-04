create table qr_sign_ins (
  id text primary key,
  code_hash bytea not null unique,
  browser_hash bytea not null,
  auth_request text not null default '',
  ip text not null,
  user_agent text not null,
  state text not null default 'pending' check (state in ('pending', 'scanned', 'approved', 'denied', 'used', 'expired')),
  user_id text references users (id) on delete cascade,
  phone_session_id text references sessions (id) on delete cascade,
  created_at timestamptz not null default now(),
  expires_at timestamptz not null
);

create index qr_sign_ins_open on qr_sign_ins (expires_at) where state in ('pending', 'scanned', 'approved');

alter table sessions drop constraint sessions_method_check,
  add constraint sessions_method_check check (method in ('passkey', 'security-key', 'totp', 'magic-link', 'recovery-codes', 'federated', 'password', 'certificate', 'kerberos', 'qr'));

alter table sign_in_events drop constraint sign_in_events_method_check,
  add constraint sign_in_events_method_check check (method in ('passkey', 'security-key', 'totp', 'magic-link', 'recovery-codes', 'federated', 'password', 'access-pass', 'certificate', 'token', 'kerberos', 'qr'));

alter table sign_in_method_settings drop constraint sign_in_method_settings_method_check,
  add constraint sign_in_method_settings_method_check check (method in ('passkey', 'security-key', 'totp', 'magic-link', 'recovery-codes', 'password', 'certificate', 'kerberos', 'qr'));

insert into sign_in_method_settings (method, enabled) values ('qr', true);
