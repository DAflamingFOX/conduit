ALTER TABLE libraries ADD COLUMN extensions TEXT NOT NULL DEFAULT
  '["mkv","mk3d","mka","webm","mp4","mov","m4v","m4a","3gp","3g2","mpeg","mpg","vob","m2ts","mts","ts","avi","asf","wmv","flv","ogg","ogv","mxf","h264","h265","hevc","av1","ivf","mp3","aac","flac","wav","aiff","ac3","eac3","opus"]'
  CHECK(json_valid(extensions));
