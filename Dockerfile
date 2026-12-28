FROM python:3.13-alpine
WORKDIR /app
ENV PYTHONUNBUFFERED=1 DB_PATH=/data/venicevote.db

COPY requirements.txt .
RUN pip install --no-cache-dir -r requirements.txt

COPY venicevote venicevote
# Program działa bez prawa zapisu w /app, więc kod kompiluje się tutaj. Nowy wolumen przejmie właściciela /data.
RUN python -m compileall -q venicevote && install -d -m 700 -o 65532 -g 65532 /data

USER 65532:65532
EXPOSE 8082
HEALTHCHECK --interval=30s --timeout=5s --start-period=15s CMD ["wget", "-qO-", "http://127.0.0.1:8082/api/health"]
CMD ["python", "-m", "venicevote"]
