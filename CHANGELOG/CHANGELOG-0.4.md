# v0.4.0

## Changes by Kind

### Improvement

- Serve public images in image projects, imported once with CDI and kept only when they match their checksum
- Serve machine types and disk types from chart values, a disk type mapping to a StorageClass
- Add zonal persistent disks, blank or from an image, backed by CDI DataVolumes, with per-project quotas, a maximum size and a computeBackend.enabled switch
