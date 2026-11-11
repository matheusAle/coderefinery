from mcore import clamp, round2


def test_clamp_lifts_a_value_below_the_range():
    assert clamp(-5, 0, 10) == 0


def test_clamp_keeps_a_value_inside_the_range():
    assert clamp(4, 0, 10) == 4


def test_round2_keeps_two_decimals():
    assert round2(2.345678) == 2.35
