package mono.core;

import static org.junit.jupiter.api.Assertions.assertEquals;

import org.junit.jupiter.api.Test;

class MathXTest {
    @Test
    void clampLiftsAValueBelowTheRange() {
        assertEquals(0, MathX.clamp(-5, 0, 10));
    }

    @Test
    void clampKeepsAValueInsideTheRange() {
        assertEquals(4, MathX.clamp(4, 0, 10));
    }

    @Test
    void round2KeepsTwoDecimals() {
        assertEquals(2.35, MathX.round2(2.345678));
    }
}
