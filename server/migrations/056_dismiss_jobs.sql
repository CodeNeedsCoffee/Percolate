-- A failed job an admin has seen can be put away. The row stays, so tonight's work isn't run again.
create or replace function admin_job(p_job uuid, p_action text) returns void
language plpgsql security definer set search_path = '' as $$
begin
  perform private.must_admin();
  if p_action = 'cancel' then
    update public.jobs set status = 'failed', error = 'cancelled', finished_at = now() where id = p_job and status = 'queued';
  elsif p_action = 'retry' then
    insert into public.jobs (kind, detail, created_by)
      select kind, detail - 'dismissed', auth.uid() from public.jobs where id = p_job and status = 'failed';
  elsif p_action = 'dismiss' then
    update public.jobs set detail = coalesce(detail, '{}') || '{"dismissed": true}' where id = p_job and status = 'failed';
  end if;
  if not found then raise exception 'not allowed for this job' using errcode = '22023'; end if;
  perform private.audit('job.' || p_action);
end $$;
