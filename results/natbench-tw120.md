natbench: 2h0m0s window, TIME_WAIT 2m0s, 4 deps conns x 20s, tests 1m0s, 10% heavy (16 conns)

| students | submissions | peak sandboxes | strategy | deps | failed on 1 NAT IP | peak ports in use (1 IP) | NAT IPs for zero failures |
|---:|---:|---:|---|---|---:|---:|---:|
| 25000 | 37192 | 1223 | static 64 | direct | 10619 (28.6%) | 1239 | 3 |
| 25000 | 37192 | 2231 | dynamic 32-1024, naive blocks | direct | 1995 (5.4%) | 2455 | 2 |
| 25000 | 37192 | 2231 | dynamic 32-1024 | direct | 1995 (5.4%) | 2455 | 2 |
| 25000 | 37192 | 2998 | pooled, cap 1024 | direct | 0 (0.0%) | 3166 | 1 |
| 25000 | 37192 | 1399 | static 64 | mirror | 6626 (17.8%) | 195 | 3 |
| 25000 | 37192 | 2399 | dynamic 32-1024, naive blocks | mirror | 124 (0.3%) | 311 | 2 |
| 25000 | 37192 | 2399 | dynamic 32-1024 | mirror | 124 (0.3%) | 311 | 2 |
| 25000 | 37192 | 2478 | pooled, cap 1024 | mirror | 0 (0.0%) | 311 | 1 |
| 100000 | 149370 | 1754 | static 64 | direct | 104527 (70.0%) | 1285 | 11 |
| 100000 | 149370 | 2762 | dynamic 32-1024, naive blocks | direct | 77767 (52.1%) | 2433 | 6 |
| 100000 | 149370 | 2762 | dynamic 32-1024 | direct | 77767 (52.1%) | 2433 | 6 |
| 100000 | 149370 | 10186 | pooled, cap 1024 | direct | 3012 (2.0%) | 10419 | 2 |
| 100000 | 149370 | 2457 | static 64 | mirror | 94515 (63.3%) | 211 | 9 |
| 100000 | 149370 | 3462 | dynamic 32-1024, naive blocks | mirror | 64108 (42.9%) | 314 | 5 |
| 100000 | 149370 | 3459 | dynamic 32-1024 | mirror | 64134 (42.9%) | 321 | 5 |
| 100000 | 149370 | 9636 | pooled, cap 1024 | mirror | 0 (0.0%) | 912 | 1 |
