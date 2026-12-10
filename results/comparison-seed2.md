| strategy | block / cap | deps | submissions | succeeded | failed: no egress | heavy tests passed | peak ports in use | p95 sandbox time | cheating blocked / leaked |
|---|---|---|---:|---:|---:|---:|---:|---:|---:|
| static | 4 / - | direct | 161 | 135 (84%) | 26 | 0/14 | 92/256 | 3.18s | 21 / 0 |
| static | 16 / - | direct | 161 | 72 (45%) | 89 | 5/14 | 37/256 | 3.18s | 6 / 0 |
| dynamic (naive blocks) | 4 / 64 | direct | 161 | 128 (80%) | 33 | 9/14 | 97/256 | 3.19s | 21 / 0 |
| dynamic | 4 / 64 | direct | 161 | 144 (89%) | 17 | 11/14 | 97/256 | 3.18s | 24 / 0 |
| pooled | - / 64 | direct | 161 | 151 (94%) | 10 | 13/14 | 105/256 | 3.19s | 30 / 0 |
| dynamic | 4 / 64 | mirror | 161 | 158 (98%) | 3 | 14/14 | 42/256 | 2.50s | 27 / 0 |
| pooled | - / 64 | mirror | 161 | 161 (100%) | 0 | 14/14 | 42/256 | 2.50s | 30 / 0 |
