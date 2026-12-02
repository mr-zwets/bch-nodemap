-- Onion (Tor) nodes per snapshot, so counts and history can be shown with or
-- without them without scanning snapshot_nodes. They are part of
-- snapshots.reachable; clearnet = reachable - reachable_onion. A node that
-- listens on both an IP and an onion address is two rows: the two cannot be
-- linked, which is why the site leaves onion nodes out by default.
alter table snapshots add column reachable_onion integer not null default 0;

-- Backfill for snapshots that already hold onion rows (an import can; the
-- crawler never ran with -tor before this migration).
update snapshots s
   set reachable_onion = c.n
  from (select snapshot_id, count(*)::int as n from snapshot_nodes where net = 'onion' group by 1) c
 where c.snapshot_id = s.id;
