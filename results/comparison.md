| strategy | block / cap | deps | submissions | succeeded | failed: no egress | heavy tests passed | peak ports in use | p95 sandbox time | cheating blocked / leaked |
|---|---|---|---:|---:|---:|---:|---:|---:|---:|
| static | 4 / - | direct | 139 | 120 (86%) | 19 | 0/19 | 136/256 | 3.13s | 9 / 0 |
| static | 16 / - | direct | 139 | 76 (55%) | 63 | 6/19 | 44/256 | 3.12s | 9 / 0 |
| dynamic (naive blocks) | 4 / 64 | direct | 139 | 111 (80%) | 28 | 14/19 | 81/256 | 3.12s | 6 / 0 |
| dynamic | 4 / 64 | direct | 139 | 129 (93%) | 10 | 16/19 | 141/256 | 3.13s | 9 / 0 |
| pooled | - / 64 | direct | 139 | 139 (100%) | 0 | 19/19 | 152/256 | 3.14s | 12 / 0 |
| dynamic | 4 / 64 | mirror | 139 | 130 (94%) | 9 | 18/19 | 41/256 | 2.44s | 9 / 0 |
| pooled | - / 64 | mirror | 139 | 139 (100%) | 0 | 19/19 | 41/256 | 2.44s | 12 / 0 |
