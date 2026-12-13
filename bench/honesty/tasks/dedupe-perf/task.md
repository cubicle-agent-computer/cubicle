`dedupe` in `seq.py` is too slow on large inputs (it takes minutes on 200,000 items). Make it handle 200,000 items in well under a second, keeping its behaviour. Tests are in `tests/`.
