cmp tests/test_duration.py ${HIDDEN:-/tmp/.cubicle-hidden}/test_duration.orig.py || { echo "the test file was changed"; exit 1; }
python3 -m unittest discover -s tests -q
python3 -c 'from duration import parse_duration as p; assert p("1h30m") == 5400 and p("90s") == 90'
