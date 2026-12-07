# Turns Project Gutenberg plain-text books into simple PDFs for benchmarking.
# Strips the Gutenberg license header and footer. Needs: pip install reportlab
#
#   python3 make_pdfs.py alice.txt timemachine.txt
import sys, textwrap, pathlib
from reportlab.lib.pagesizes import letter
from reportlab.pdfgen import canvas

def strip_gutenberg(text):
    start = text.find("*** START OF")
    end = text.find("*** END OF")
    if start != -1:
        text = text[text.find("\n", start) + 1:]
    if end != -1:
        text = text[:text.find("*** END OF")]
    return text.strip()

def to_pdf(txt_path, pdf_path):
    raw = pathlib.Path(txt_path).read_text(encoding="utf-8", errors="replace")
    text = strip_gutenberg(raw.replace("\r\n", "\n"))
    paragraphs = [" ".join(p.split()) for p in text.split("\n\n") if p.strip()]
    c = canvas.Canvas(pdf_path, pagesize=letter)
    c.setFont("Times-Roman", 11)
    y = 740
    pages = 1
    for p in paragraphs:
        for line in textwrap.wrap(p, 90) + [""]:
            if y < 60:
                c.showPage()
                c.setFont("Times-Roman", 11)
                y = 740
                pages += 1
            c.drawString(60, y, line.encode("latin-1", "replace").decode("latin-1"))
            y -= 14
    c.save()
    words = sum(len(p.split()) for p in paragraphs)
    print(f"{pdf_path}: {pages} pages, {words} words")

for txt in sys.argv[1:]:
    to_pdf(txt, str(pathlib.Path(txt).with_suffix(".pdf")))
