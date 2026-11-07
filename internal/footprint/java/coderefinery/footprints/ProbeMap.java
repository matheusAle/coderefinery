package coderefinery.footprints;

import java.io.IOException;
import java.io.PrintWriter;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.Paths;
import java.util.ArrayList;
import java.util.HashMap;
import java.util.List;
import java.util.Map;
import java.util.TreeMap;
import java.util.stream.Collectors;
import java.util.stream.Stream;

import org.jacoco.core.analysis.Analyzer;
import org.jacoco.core.analysis.CoverageBuilder;
import org.jacoco.core.analysis.IClassCoverage;
import org.jacoco.core.data.ExecutionData;
import org.jacoco.core.data.ExecutionDataStore;
import org.jacoco.core.internal.data.CRC64;
import org.jacoco.core.internal.flow.ClassProbesAdapter;
import org.jacoco.core.internal.flow.ClassProbesVisitor;
import org.jacoco.core.internal.flow.IFrame;
import org.jacoco.core.internal.flow.LabelInfo;
import org.jacoco.core.internal.flow.MethodProbesVisitor;
import org.jacoco.core.internal.instr.InstrSupport;
import org.objectweb.asm.ClassReader;
import org.objectweb.asm.Handle;
import org.objectweb.asm.Label;

/**
 * coderefinery per-test footprints (docs/design-footprints.md §6d): maps the
 * JaCoCo probes of compiled classes to source lines, once per run.
 *
 * <pre>
 * java coderefinery.footprints.ProbeMap &lt;out&gt; &lt;classes dir&gt;...
 * </pre>
 *
 * Per class with code: {@code C id vmname package sourcefile}, {@code L} its
 * executable lines, then {@code P probe from to lines} for every probe: the
 * control-flow edge it sits on (the line it leaves and the line it enters, 0
 * when it leaves the method) and the lines JaCoCo credits when that probe
 * alone is set (its chain back to the nearest merge point). Lines are comma
 * separated, fields tab separated.
 */
public final class ProbeMap {
    private ProbeMap() {
    }

    public static void main(String[] args) throws IOException {
        try (PrintWriter out = new PrintWriter(Files.newBufferedWriter(Paths.get(args[0]), StandardCharsets.UTF_8))) {
            for (int i = 1; i < args.length; i++) {
                List<Path> classes;
                try (Stream<Path> walk = Files.walk(Paths.get(args[i]))) {
                    classes = walk.filter(p -> p.toString().endsWith(".class")).sorted().collect(Collectors.toList());
                }
                for (Path p : classes) {
                    emit(out, Files.readAllBytes(p));
                }
            }
        }
    }

    private static void emit(PrintWriter out, byte[] bytes) throws IOException {
        long id = CRC64.classId(bytes);
        ClassReader reader = InstrSupport.classReaderFor(bytes);
        String name = reader.getClassName();
        IClassCoverage all = analyze(bytes, id, name, null);
        if (all == null) {
            return;
        }
        Edges edges = new Edges();
        reader.accept(new ClassProbesAdapter(edges, false), 0);
        String source = all.getSourceFileName() == null ? "" : all.getSourceFileName();
        out.printf("C\t%016x\t%s\t%s\t%s%n", id, name, all.getPackageName(), source);
        out.printf("L\t%s%n", lines(all, false));
        for (Map.Entry<Integer, int[]> e : edges.edges.entrySet()) {
            boolean[] one = new boolean[edges.count];
            one[e.getKey()] = true;
            IClassCoverage alone = analyze(bytes, id, name, one);
            out.printf("P\t%d\t%d\t%d\t%s%n", e.getKey(), e.getValue()[0], e.getValue()[1],
                    alone == null ? "" : lines(alone, true));
        }
    }

    private static IClassCoverage analyze(byte[] bytes, long id, String name, boolean[] probes) throws IOException {
        ExecutionDataStore store = new ExecutionDataStore();
        if (probes != null) {
            store.put(new ExecutionData(id, name, probes));
        }
        CoverageBuilder builder = new CoverageBuilder();
        new Analyzer(store, builder).analyzeClass(bytes, name);
        for (IClassCoverage c : builder.getClasses()) {
            return c;
        }
        return null;
    }

    /** The lines with code (covered: with covered code), comma separated. */
    private static String lines(IClassCoverage c, boolean covered) {
        StringBuilder b = new StringBuilder();
        for (int l = c.getFirstLine(); l >= 0 && l <= c.getLastLine(); l++) {
            int n = covered ? c.getLine(l).getInstructionCounter().getCoveredCount()
                    : c.getLine(l).getInstructionCounter().getTotalCount();
            if (n > 0) {
                b.append(b.length() == 0 ? "" : ",").append(l);
            }
        }
        return b.toString();
    }

    /** The edge of every probe, numbered as JaCoCo's instrumenter numbers them. */
    static final class Edges extends ClassProbesVisitor {
        final Map<Integer, int[]> edges = new TreeMap<>();
        int count;

        @Override
        public MethodProbesVisitor visitMethod(int access, String name, String desc, String signature, String[] exceptions) {
            return new MethodEdges();
        }

        @Override
        public void visitTotalProbeCount(int count) {
            this.count = count;
        }

        final class MethodEdges extends MethodProbesVisitor {
            private int line;
            private final List<Label> pending = new ArrayList<>();
            private final Map<Label, Integer> lineOf = new HashMap<>();
            private final List<Object[]> todo = new ArrayList<>(); // probe, from line, target label (null: exit)
            private int fallthrough = -1;
            private int fallthroughFrom;

            private void insn() {
                for (Label l : pending) {
                    lineOf.put(l, line);
                }
                pending.clear();
            }

            @Override
            public void visitLabel(Label label) {
                pending.add(label);
                if (fallthrough >= 0) {
                    todo.add(new Object[] {fallthrough, fallthroughFrom, label});
                    fallthrough = -1;
                }
            }

            @Override
            public void visitLineNumber(int number, Label start) {
                line = number;
            }

            @Override
            public void visitProbe(int probeId) {
                fallthrough = probeId;
                fallthroughFrom = line;
            }

            @Override
            public void visitInsnWithProbe(int opcode, int probeId) {
                insn();
                todo.add(new Object[] {probeId, line, null});
            }

            @Override
            public void visitJumpInsnWithProbe(int opcode, Label label, int probeId, IFrame frame) {
                insn();
                todo.add(new Object[] {probeId, line, label});
            }

            @Override
            public void visitTableSwitchInsnWithProbes(int min, int max, Label dflt, Label[] labels, IFrame frame) {
                insn();
                switchEdges(dflt, labels);
            }

            @Override
            public void visitLookupSwitchInsnWithProbes(Label dflt, int[] keys, Label[] labels, IFrame frame) {
                insn();
                switchEdges(dflt, labels);
            }

            private void switchEdges(Label dflt, Label[] labels) {
                List<Label> all = new ArrayList<>();
                all.add(dflt);
                for (Label l : labels) {
                    all.add(l);
                }
                List<Integer> seen = new ArrayList<>();
                for (Label l : all) {
                    int probe = LabelInfo.getProbeId(l);
                    if (probe != LabelInfo.NO_PROBE && !seen.contains(probe)) {
                        seen.add(probe);
                        todo.add(new Object[] {probe, line, l});
                    }
                }
            }

            @Override
            public void visitInsn(int opcode) {
                insn();
            }

            @Override
            public void visitIntInsn(int opcode, int operand) {
                insn();
            }

            @Override
            public void visitVarInsn(int opcode, int var) {
                insn();
            }

            @Override
            public void visitTypeInsn(int opcode, String type) {
                insn();
            }

            @Override
            public void visitFieldInsn(int opcode, String owner, String name, String desc) {
                insn();
            }

            @Override
            public void visitMethodInsn(int opcode, String owner, String name, String desc, boolean itf) {
                insn();
            }

            @Override
            public void visitInvokeDynamicInsn(String name, String desc, Handle bsm, Object... bsmArgs) {
                insn();
            }

            @Override
            public void visitJumpInsn(int opcode, Label label) {
                insn();
            }

            @Override
            public void visitLdcInsn(Object value) {
                insn();
            }

            @Override
            public void visitIincInsn(int var, int increment) {
                insn();
            }

            @Override
            public void visitTableSwitchInsn(int min, int max, Label dflt, Label... labels) {
                insn();
            }

            @Override
            public void visitLookupSwitchInsn(Label dflt, int[] keys, Label[] labels) {
                insn();
            }

            @Override
            public void visitMultiANewArrayInsn(String desc, int dims) {
                insn();
            }

            @Override
            public void visitEnd() {
                insn();
                for (Object[] t : todo) {
                    Label target = (Label) t[2];
                    int to = target == null ? 0 : lineOf.getOrDefault(target, 0);
                    edges.put((Integer) t[0], new int[] {(Integer) t[1], to});
                }
            }
        }
    }
}
