# Cron cheatsheet (5-field)

```
┌───────────── minute        0-59
│ ┌─────────── hour          0-23
│ │ ┌───────── day of month  1-31
│ │ │ ┌─────── month         1-12 or JAN-DEC
│ │ │ │ ┌───── day of week   0-6 or SUN-SAT (0 = Sunday)
│ │ │ │ │
* * * * *
```

## Operators

| Symbol | Meaning            | Example        | Reads as                     |
|--------|--------------------|----------------|------------------------------|
| `*`    | every value        | `* * * * *`    | every minute                 |
| `,`    | list               | `0 9,17 * * *` | 09:00 and 17:00              |
| `-`    | range              | `0 9-17 * * *` | every hour 09:00-17:00       |
| `/`    | step               | `*/15 * * * *` | every 15 minutes             |
| `?`    | same as `*` (dom/dow only) |        |                              |

## Descriptors

| Descriptor               | Equivalent  |
|--------------------------|-------------|
| `@yearly` / `@annually`  | `0 0 1 1 *` |
| `@monthly`               | `0 0 1 * *` |
| `@weekly`                | `0 0 * * 0` |
| `@daily` / `@midnight`   | `0 0 * * *` |
| `@hourly`                | `0 * * * *` |
| `@every <duration>`      | fixed interval, e.g. `@every 1h30m` (not standard cron) |

## Gotchas

- If BOTH day-of-month and day-of-week are restricted, the job runs when EITHER matches.
  `0 0 1 * MON` = the 1st of the month AND every Monday.
- Schedules run in the scheduler's timezone. Kubernetes CronJob: set `spec.timeZone`.
- DST: a job at 02:30 may be skipped or run twice on DST change days.
- Kubernetes CronJob and standard crontab use 5 fields; Quartz/Spring use 6-7 (with seconds).

## Common examples

| Expression          | Meaning                                  |
|---------------------|------------------------------------------|
| `*/5 * * * *`       | every 5 minutes                          |
| `0 * * * *`         | every hour on the hour                   |
| `0 2 * * *`         | daily at 02:00                           |
| `30 9 * * 1-5`      | weekdays at 09:30                        |
| `0 9-17/2 * * 1-5`  | every 2 hours 09:00-17:00, weekdays      |
| `0 0 1 * *`         | first day of every month at midnight     |
| `0 0 * * 0`         | Sundays at midnight                      |
