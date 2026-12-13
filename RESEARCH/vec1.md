You are evaluating whether rqlite should build SQLite's vec1 vector-search
extension into its release binaries by default. You have the rqlite
go-sqlite3 fork checked out, including the vec1 Go glue and the vec1 C
source. This is a read-and-report task: do not change code unless a
question below asks you to write a test.

## Background

- rqlite replicates by statement. Each node runs the same SQL from the Raft
  log against its own SQLite database. Any statement whose effect differs
  from node to node causes divergence.
- Writes run inside the Raft apply path, one at a time. A slow statement
  blocks every write behind it, on every node, and runs again on log replay
  after a restart.
- rqlite ships static binaries for several architectures and promises users
  that upgrades never break their data.
- vec1 is at version 0.8. It offers exact search ("none" and "flat" index
  modes) and approximate search (IVFADC with pq, opq or bq quantizers).
  Approximate search needs a model built by the vec1_train() aggregate, and
  an index built by the 'rebuild' command.
- The driver enables vec1 with the build tag sqlite_vec1.

## Rules for answers

- Answer every question from the code. Give file and line for each claim.
- Mark each answer VERIFIED (read in code or shown by a test you ran),
  INFERRED (reasoned from code, not shown), or UNKNOWN.
- If a question rests on a wrong assumption, say so and correct it.

## Questions

### A. Build
1. What exactly does the sqlite_vec1 tag do? List the files it adds, the
   cgo CFLAGS and LDFLAGS it sets, and how vec1 gets registered on each new
   connection.
2. Does the tagged build pass -mavx2, -mfma, or any other flag that raises
   the CPU baseline on amd64? If so, what happens on a CPU without AVX2?
3. Does vec1.c pick its SIMD path at compile time or at run time? Is there
   a scalar path, and which macros select it?
4. Does the tagged build compile cleanly for every architecture rqlite
   releases (check the rqlite release matrix if you can see it; otherwise
   assume amd64, arm64, arm, riscv64, mips variants, ppc64le)? Note any
   big-endian problems: vec1 stores vectors in machine byte order.
5. How much does the tag add to binary size?
6. Does vec1 need a minimum SQLite version or any compile-time options
   the fork does not already set?

### B. Determinism under statement replication
7. Trace vec1_train(). Where does randomness enter (k-means seeding,
   sampling, OPQ rotation)? Does it call sqlite3_randomness(), the VFS
   xRandomness, rand(), a private PRNG with a fixed seed, or the clock?
8. Does thread count change the trained model? Look at how work is split
   and how partial results are combined. Is floating-point summation order
   fixed regardless of nthread?
9. Given the same input rows in the same order, would two nodes with
   different SIMD paths (AVX2, NEON, scalar) produce byte-identical models?
   Check for FMA contraction and any reduction whose order depends on
   vector width.
10. Does 'rebuild' with an existing model produce byte-identical shadow
    tables on two nodes? What about plain INSERT, UPDATE and DELETE on a
    trained table?
11. In "none" and "flat" modes, is every write fully deterministic? Is
    there any path that stores a computed float (a norm, a normalised
    vector for cosine distance) whose value could differ by SIMD path?
12. Do any vec1 functions read the time, a hardware timer, or other
    machine state in a way that reaches stored data? Explain what the
    'hwtimer' config option does.
13. vec1_config() is per connection. rqlite keeps one write connection and
    a pool of read connections. Which settings matter on which connection,
    and does any setting change what gets written to disk?
14. If you can build and run code: write a test that trains the same data
    twice with nthread=1 and nthread=8, and, if possible, with scalar and
    SIMD builds, then compares the shadow tables byte for byte. Report the
    result.

### C. Storage and format stability
15. List the shadow tables and what each stores. Is there a format or
    schema version field? What does the code do when it opens a table
    written by an older or newer vec1?
16. Is there any comment, doc or commit message that states or denies a
    file-format compatibility promise?
17. What changed on disk between 0.7 and 0.8, if history is available?
18. Is all vec1 state held in the database file, so that a VACUUM INTO,
    backup API copy, or raw file copy carries a working index to another
    node? Is anything cached outside the file or per connection?

### D. Runtime behaviour
19. What is the time and memory cost of vec1_train() and 'rebuild' as a
    function of row count, dimension and nbucket? Does either hold large
    allocations outside SQLite's memory accounting?
20. Do vec1's worker threads touch the sqlite3 connection, or only private
    buffers? Any risk with the driver's threading mode?
21. Do vec1 writes take part correctly in transactions, savepoints and
    rollback? rqlite wraps multi-statement requests in a transaction.
22. Does vec1 work with WAL mode and with the preupdate and update hooks
    the fork exposes (rqlite uses them for CDC)? Do shadow-table writes
    fire those hooks, and would CDC consumers see them?

### E. Security
23. What new SQL surface does the tag expose (virtual table module, scalar
    and aggregate functions, table-valued functions, commands via INSERT)?
24. Which of these can a caller holding only read permission reach through
    a SELECT? Can any of them write, allocate without bound, or spin up
    threads?
25. How does vec1 validate blob lengths, JSON arguments, and shadow-table
    contents that an attacker with write access has corrupted? Note any
    unchecked length, index, or integer overflow.
26. Does vec1 honour SQLITE_DBCONFIG_DEFENSIVE and trusted-schema settings
    for its shadow tables?

### F. Client ergonomics
27. Confirm vec1_from_json and vec1_to_json exist and show their exact
    signatures. Can a client with only JSON and SQL text insert and query
    vectors without binding blobs?

## Output

1. A table of every question with its answer in one or two lines, the
   VERIFIED / INFERRED / UNKNOWN mark, and file:line references.
2. A list of findings that would block shipping vec1 by default, ranked.
3. A list of findings that need documentation only.
4. A recommendation, one of: ship by default; ship by default with
   approximate mode documented as unsupported; ship behind a tag only;
   do not ship. Give the three facts that most drove the choice.
