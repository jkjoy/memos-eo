-- Only the server may read the records (which include credentials) or commit a batch.
create table if not exists public.memos_head (
  singleton boolean primary key default true check (singleton),
  revision bigint not null default 0,
  sequences jsonb not null default '{}'
);
insert into public.memos_head(singleton) values (true) on conflict do nothing;
create table if not exists public.memos_records (
  kind text not null check (kind in ('system_setting','user','user_setting','space','space_member',
    'memo','memo_relation','attachment','idp','inbox','reaction','memo_share','user_identity','memo_embedding')),
  rid bigint not null,
  revision bigint not null,
  body jsonb check (jsonb_typeof(body) = 'object'),
  primary key (kind,rid)
);
create index if not exists memos_record_changes on public.memos_records(revision);
alter table public.memos_records enable row level security;
alter table public.memos_head enable row level security;
revoke all on public.memos_records, public.memos_head from public, anon, authenticated;
grant select,insert,update on public.memos_records, public.memos_head to service_role;

-- One MVCC snapshot per page. Clients restart if the head changes between pages.
create or replace function public.memos_pull(since_rev bigint, after_kind text, after_id bigint)
returns jsonb language sql stable security invoker set search_path = pg_catalog as $$
  with candidates as (
    select kind,rid,body, sum(coalesce(octet_length(body::text),0)+100) over (order by kind,rid) as cumulative
    from (select kind,rid,body from public.memos_records
          where revision > since_rev and (kind,rid) > (after_kind,after_id)
            and (since_rev > 0 or body is not null) order by kind,rid limit 101) s
  ), page as (
    select kind,rid,body from candidates where cumulative - coalesce(octet_length(body::text),0)-100 < 524288
    order by kind,rid limit 100
  )
  select jsonb_build_object('revision',revision,'sequences',sequences,
    'rows',coalesce((select jsonb_agg(to_jsonb(p) order by kind,rid) from page p),'[]'::jsonb),
    'more',(select count(*) from candidates) > (select count(*) from page))
  from public.memos_head where singleton;
$$;

-- Compare-and-swap the entire request, including its session and permission changes.
-- A NULL body is a deletion marker for other warm replicas, never the previous content.
create or replace function public.memos_commit(expected_rev bigint, changes jsonb, counters jsonb)
returns bigint language plpgsql security invoker set search_path = pg_catalog as $$
declare new_rev bigint;
begin
  update public.memos_head set revision=revision+1, sequences=counters
  where singleton and revision=expected_rev returning revision into new_rev;
  if not found then return -1; end if;
  insert into public.memos_records(kind,rid,revision,body)
  select kind,rid,new_rev,body from jsonb_to_recordset(changes) as r(kind text,rid bigint,body jsonb)
  on conflict (kind,rid) do update set revision=excluded.revision,body=excluded.body;
  return new_rev;
end;
$$;
revoke all on function public.memos_pull(bigint,text,bigint), public.memos_commit(bigint,jsonb,jsonb) from public,anon,authenticated;
grant execute on function public.memos_pull(bigint,text,bigint), public.memos_commit(bigint,jsonb,jsonb) to service_role;
