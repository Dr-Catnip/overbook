#!/usr/bin/env bash
# Benchmark overbook on one GPU: every model on every PDF with 1 worker,
# then a worker-count sweep on one book. Run it from a folder that holds
# ./overbook and a pdfs/ folder. Safe to rerun: finished runs are skipped.
#
#   nohup bash bench.sh > bench.log 2>&1 &
#   tail -f bench.log
#
# Settings (environment variables):
#   MODELS      models to test            (default: gemma4:e4b gemma4:26b gemma4:31b)
#   WORKERS     worker counts for sweep   (default: 2 4 8; 1 worker comes from phase A)
#   SCALE_BOOK  PDF name for the sweep    (default: timemachine)
#   MATH_BOOKS  PDFs run with -math=true  (default: tunneling)
#   HOST        Ollama address            (default: http://127.0.0.1:11434)
#   FORCE=1     run even if another process holds GPU memory

set -u

MODELS="${MODELS:-gemma4:e4b gemma4:26b gemma4:31b}"
WORKERS="${WORKERS:-2 4 8}"
SCALE_BOOK="${SCALE_BOOK:-timemachine}"
MATH_BOOKS="${MATH_BOOKS:-tunneling}"
HOST="${HOST:-http://127.0.0.1:11434}"

[ -x ./overbook ] || { echo "error: ./overbook not found or not executable"; exit 1; }
ls pdfs/*.pdf > /dev/null 2>&1 || { echo "error: no PDFs in pdfs/"; exit 1; }
curl -fs "$HOST/api/tags" > /dev/null || { echo "error: Ollama is not answering at $HOST"; exit 1; }

used=$(nvidia-smi --query-gpu=memory.used --format=csv,noheader,nounits | head -1 | tr -d ' ')
mine=$(nvidia-smi --query-compute-apps=used_memory --format=csv,noheader,nounits | awk '{s+=$1} END {print s+0}')
foreign=$((used - mine))
if [ "$foreign" -gt 2000 ] && [ "${FORCE:-0}" != 1 ]; then
    echo "error: ${foreign} MiB of GPU memory is used by processes outside this container."
    echo "The GPU is probably shared, so results would be unreliable and big models may hang."
    echo "Deploy a different pod, or set FORCE=1 to run anyway."
    exit 1
fi

mkdir -p runs
GPU=$(nvidia-smi --query-gpu=name --format=csv,noheader | head -1 | sed 's/NVIDIA //; s/[^A-Za-z0-9]/-/g')
{ date -u; nvidia-smi; ollama --version; ollama list; env | grep '^OLLAMA_'; } > runs/env.txt 2>&1

preload() {
    echo "--- loading $1 ($(date -u +%T))"
    curl -fs "$HOST/api/generate" -d "{\"model\":\"$1\",\"keep_alive\":\"30m\"}" > /dev/null \
        || echo "warning: could not preload $1"
}

math_for() {
    for b in $MATH_BOOKS; do
        [ "$b" = "$1" ] && { echo true; return; }
    done
    echo false
}

run() {
    local model=$1 book=$2 workers=$3
    local math
    math=$(math_for "$book")
    [ -f "pdfs/$book.pdf" ] || { echo "skip: pdfs/$book.pdf not found"; return; }
    local name="$GPU-${model//:/-}-$book-w$workers-$math"
    if [ -f "runs/$name.summary.json" ]; then
        echo "skip: $name already done"
        return
    fi
    echo "=== $name ($(date -u +%T))"
    ./overbook -in "pdfs/$book.pdf" -model "$model" -host "$HOST" -workers "$workers" \
        -math="$math" -out "runs/$name.jsonl" > "runs/$name.log" 2>&1
    grep -E "chunks:|pairs:|time:" "runs/$name.log" || tail -3 "runs/$name.log"
    { echo "### $name"; ollama ps; } >> runs/ollama-ps.txt 2>&1
}

echo "### GPU: $GPU"
echo "### phase A: every model on every PDF, 1 worker ($(date -u +%T))"
for model in $MODELS; do
    preload "$model"
    for pdf in pdfs/*.pdf; do
        run "$model" "$(basename "$pdf" .pdf)" 1
    done
done

echo "### phase B: worker sweep on $SCALE_BOOK ($(date -u +%T))"
for model in $MODELS; do
    preload "$model"
    for workers in $WORKERS; do
        run "$model" "$SCALE_BOOK" "$workers"
    done
done

cp -f "${OLLAMA_LOG:-/workspace/ollama.log}" runs/ 2>/dev/null
tar czf runs.tar.gz runs
echo "### all done ($(date -u +%T)): $(ls runs/*.summary.json | wc -l) runs, results in runs.tar.gz"
