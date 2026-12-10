natbench: 2h0m0s window, TIME_WAIT 30s, 4 deps conns x 20s, tests 1m0s, 10% heavy (16 conns)

| students | submissions | peak sandboxes | strategy | deps | failed on 1 NAT IP | peak ports in use (1 IP) | NAT IPs for zero failures |
|---:|---:|---:|---|---|---:|---:|---:|
| 250 | 355 | 35 | static 64 | direct | 0 (0.0%) | 60 | 1 |
| 250 | 355 | 35 | dynamic 32-1024, naive blocks | direct | 0 (0.0%) | 60 | 1 |
| 250 | 355 | 35 | dynamic 32-1024 | direct | 0 (0.0%) | 60 | 1 |
| 250 | 355 | 35 | pooled, cap 1024 | direct | 0 (0.0%) | 60 | 1 |
| 250 | 355 | 29 | static 64 | mirror | 0 (0.0%) | 32 | 1 |
| 250 | 355 | 29 | dynamic 32-1024, naive blocks | mirror | 0 (0.0%) | 32 | 1 |
| 250 | 355 | 29 | dynamic 32-1024 | mirror | 0 (0.0%) | 32 | 1 |
| 250 | 355 | 29 | pooled, cap 1024 | mirror | 0 (0.0%) | 32 | 1 |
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
| 100000 | 149370 | 11673 | pooled, cap 1024 | direct | 0 (0.0%) | 11937 | 1 |
| 100000 | 149370 | 2457 | static 64 | mirror | 94515 (63.3%) | 211 | 9 |
| 100000 | 149370 | 3465 | dynamic 32-1024, naive blocks | mirror | 64062 (42.9%) | 314 | 5 |
| 100000 | 149370 | 3465 | dynamic 32-1024 | mirror | 64062 (42.9%) | 314 | 5 |
| 100000 | 149370 | 9636 | pooled, cap 1024 | mirror | 0 (0.0%) | 912 | 1 |
| 250000 | 373213 | 2846 | static 64 | direct | 316578 (84.8%) | 1296 | 28 |
| 250000 | 373213 | 3854 | dynamic 32-1024, naive blocks | direct | 277838 (74.4%) | 2371 | 14 |
| 250000 | 373213 | 3854 | dynamic 32-1024 | direct | 277838 (74.4%) | 2371 | 14 |
| 250000 | 373213 | 27657 | pooled, cap 1024 | direct | 2017 (0.5%) | 27834 | 2 |
| 250000 | 373213 | 4612 | static 64 | mirror | 302637 (81.1%) | 227 | 21 |
| 250000 | 373213 | 5620 | dynamic 32-1024, naive blocks | mirror | 255852 (68.6%) | 320 | 11 |
| 250000 | 373213 | 5620 | dynamic 32-1024 | mirror | 255852 (68.6%) | 320 | 11 |
| 250000 | 373213 | 24184 | pooled, cap 1024 | mirror | 0 (0.0%) | 1817 | 1 |
