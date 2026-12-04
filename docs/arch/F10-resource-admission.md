# F10: resource admission

Before a daemon starts an engine it measures host available memory and requires
VM RAM plus 2 GiB of headroom. The admission registry accounts for concurrent
pending starts. An explicit `vm start --force` / Operation.force bypasses the
memory gate; it does not bypass package/disk ownership or engine validation.
The scheduler recognizes foreground, background and pool priorities.

Linux reads MemAvailable, Windows uses GlobalMemoryStatusEx and macOS derives
available pages from vm_stat. Admission errors identify the required/available
MiB. The pressure policy requires more than 90% usage for ten continuous seconds;
a lower sample resets the interval. Its policy tests do not constitute an active
pressure monitor: background sampling and OS CPU/QoS allocation are still to be
connected. No idle UI timer is involved.

Pool.Lease/Return remains explicitly Unimplemented until CoW device creation and
runtime ownership are integrated. Windows engines currently have kill-on-close
Job Object ownership; restricted process tokens are applied before launch. CPU quotas and cgroup/QoS
configuration remain separate platform work.
