# Source-owned strategy metadata

An upload can describe a revision twice: in the request and in the module. If they disagree, the registry can identify different code from the code the author intended to publish.

Use the module’s exported metadata as the sole source of identity. The upload carries the source; clients cannot repair incomplete metadata with request fields. Move additional aliases separately.
